package edgenode

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/logging"
)

// What passes between this relay and a computer right now, for the owner of that
// computer: packets counted one by one, and the last requests. It is kept in memory
// while the computer is connected. It holds no address, path or content.

const maxFlowEvents = 40

// meter counts the packets of one connection.
type meter struct {
	sent, received atomic.Int64 // as seen by this relay
	roundTrip      atomic.Int64 // microseconds, smoothed by the protocol
}

// meters finds the meter of a connection. The protocol makes it before the
// connection is handed to anyone, and forgets it when the connection ends.
type meters struct {
	mu   sync.Mutex
	open map[quic.ConnectionTracingID]*meter
}

func (m *meters) trace(ctx context.Context, _ logging.Perspective, _ quic.ConnectionID) *logging.ConnectionTracer {
	id, ok := ctx.Value(quic.ConnectionTracingKey).(quic.ConnectionTracingID)
	if !ok {
		return nil
	}
	count := &meter{}
	m.mu.Lock()
	m.open[id] = count
	m.mu.Unlock()
	return &logging.ConnectionTracer{
		SentShortHeaderPacket: func(*logging.ShortHeader, logging.ByteCount, logging.ECN, *logging.AckFrame, []logging.Frame) {
			count.sent.Add(1)
		},
		ReceivedShortHeaderPacket: func(*logging.ShortHeader, logging.ByteCount, logging.ECN, []logging.Frame) {
			count.received.Add(1)
		},
		UpdatedMetrics: func(rtt *logging.RTTStats, _, _ logging.ByteCount, _ int) {
			count.roundTrip.Store(rtt.SmoothedRTT().Microseconds())
		},
		Close: func() {
			m.mu.Lock()
			delete(m.open, id)
			m.mu.Unlock()
		},
	}
}

func (m *meters) of(connection *quic.Conn) *meter {
	id, _ := connection.Context().Value(quic.ConnectionTracingKey).(quic.ConnectionTracingID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if count := m.open[id]; count != nil {
		return count
	}
	return &meter{} // it has just ended
}

// FlowEvent is one request that reached a computer, or one that it made.
type FlowEvent struct {
	ID     int64     `json:"id"` // grows by one for each computer
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"` // visit, connection or report
	Share  string    `json:"share,omitempty"`
	Who    string    `json:"who,omitempty"` // the name its owner gave; empty for an unnamed visitor
	Status int       `json:"status,omitempty"`
	// Millis is how long the computer took to answer, as seen by this relay. For a
	// report, which the computer makes, it is the round trip of the connection.
	Millis float64 `json:"ms"`
}

type flow struct {
	*meter
	mu     sync.Mutex
	last   int64
	events []FlowEvent
}

func (f *flow) add(event FlowEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last++
	event.ID = f.last
	if f.events = append(f.events, event); len(f.events) > maxFlowEvents {
		f.events = append([]FlowEvent(nil), f.events[len(f.events)-maxFlowEvents:]...)
	}
}

// follow continues the numbers of the connection that this one takes over from.
func (f *flow) follow(previous *flow) {
	previous.mu.Lock()
	last, events := previous.last, append([]FlowEvent(nil), previous.events...)
	previous.mu.Unlock()
	f.sent.Add(previous.sent.Load())
	f.received.Add(previous.received.Load())
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last, f.events = last, events
}

func (f *flow) recent() []FlowEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FlowEvent{}, f.events...)
}

func milliseconds(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// reached notes that a computer answered somebody's request.
func (r *Relay) reached(grant Grant, kind, who string, status int, took time.Duration) {
	r.mu.Lock()
	current := r.sessions[grant.Node]
	r.mu.Unlock()
	if current != nil {
		current.flow.add(FlowEvent{At: r.config.now().Add(-took).UTC(), Kind: kind, Share: grant.Share, Who: who, Status: status, Millis: milliseconds(took)})
	}
}

// LiveComputer is what passes at one computer. Sent and Received are the
// computer's own view, counted since Since.
type LiveComputer struct {
	Name     string      `json:"name"`
	Online   bool        `json:"online"`
	Since    *time.Time  `json:"since,omitempty"`
	Sent     int64       `json:"sent"`
	Received int64       `json:"received"`
	Millis   float64     `json:"ms"`
	Events   []FlowEvent `json:"events"`
}

// liveComputers shows an account its own computers and no others.
func (r *Relay) liveComputers(account string) []LiveComputer {
	live := []LiveComputer{}
	names, records := r.store.nodes()
	for _, name := range names {
		if account == "" || records[name].Account != account {
			continue
		}
		r.mu.Lock()
		current := r.sessions[name]
		r.mu.Unlock()
		item := LiveComputer{Name: name, Online: current != nil, Events: []FlowEvent{}}
		if current != nil {
			item.Since, item.Events = &current.since, current.flow.recent()
			item.Sent, item.Received = current.flow.received.Load(), current.flow.sent.Load()
			item.Millis = float64(current.flow.roundTrip.Load()) / 1000
		}
		live = append(live, item)
	}
	return live
}
