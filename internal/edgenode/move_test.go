package edgenode

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// gate passes UDP packets on to a relay while it is open, as a network that
// blocks UDP only some of the time.
type udpGate struct {
	address string
	open    atomic.Bool
	tried   atomic.Int64 // packets that arrived from computers
}

func newUDPGate(t *testing.T, relay string) *udpGate {
	front, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := &udpGate{address: front.LocalAddr().String()}
	t.Cleanup(func() { front.Close() })
	go func() {
		backs := map[string]net.Conn{}
		defer func() {
			for _, back := range backs {
				back.Close()
			}
		}()
		buffer := make([]byte, 4096)
		for {
			size, from, err := front.ReadFrom(buffer)
			if err != nil {
				return
			}
			g.tried.Add(1)
			if !g.open.Load() {
				continue
			}
			back := backs[from.String()]
			if back == nil {
				if back, err = net.Dial("udp", relay); err != nil {
					continue
				}
				backs[from.String()] = back
				go func() {
					answer := make([]byte, 4096)
					for {
						size, err := back.Read(answer)
						if err != nil {
							return
						}
						if g.open.Load() {
							_, _ = front.WriteTo(answer[:size], from)
						}
					}
				}()
			}
			_, _ = back.Write(buffer[:size])
		}
	}()
	return g
}

func startGated(t *testing.T) (*network, *udpGate) {
	n := startFallback(t)
	gate := newUDPGate(t, n.config.Listen)
	n.stop()
	n.config.Endpoints = []string{gate.address, n.config.Endpoints[0]}
	n.start()
	return n, gate
}

func quickMoves(node *Node) {
	node.moving = moveTiming{first: 100 * time.Millisecond, longest: 400 * time.Millisecond, trials: 3, between: 20 * time.Millisecond,
		answer: time.Second, steady: time.Minute, quiet: 300 * time.Millisecond}
}

func lineOf(node *Node) string {
	view, err := node.View()
	if err != nil || view.Status.State != "connected" {
		return ""
	}
	return view.Status.Endpoint
}

func (r *Relay) spares() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.spare) }

func TestMovesToDirectWithoutCuttingVisits(t *testing.T) {
	n, gate := startGated(t)
	node := n.join("alice")
	quickMoves(node)
	n.run(node)
	address := n.approved(node, "alice", echoServer(t))
	eventually(t, "the fallback", func() bool { return isFallback(lineOf(node)) })

	// A visit that is open all the time.
	visit, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer visit.Close()
	_ = visit.SetDeadline(time.Now().Add(20 * time.Second))
	say := func(text string) {
		t.Helper()
		if _, err := visit.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
		heard := make([]byte, len(text))
		if _, err := io.ReadFull(visit, heard); err != nil || !bytes.Equal(heard, []byte(text)) {
			t.Fatal(string(heard), err)
		}
	}
	say("before")
	n.relay.mu.Lock()
	since, last := n.relay.sessions["alice"].since, n.relay.sessions["alice"].flow.recent()
	n.relay.mu.Unlock()

	gate.open.Store(true)
	for deadline := time.Now().Add(15 * time.Second); lineOf(node) != gate.address; {
		if time.Now().After(deadline) {
			t.Fatal("still on the fallback")
		}
		say("during")
		if err := echo(address, []byte("new visit")); err != nil { // none may fail at any moment
			t.Fatal(err)
		}
	}
	if err := echo(address, []byte("new visit")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * node.moving.quiet)
	say("after") // still on the earlier connection, which stays open for it
	if n.relay.spares() != 1 {
		t.Fatal("the earlier connection was not kept", n.relay.spares())
	}
	n.relay.mu.Lock()
	current := n.relay.sessions["alice"]
	n.relay.mu.Unlock()
	if events := current.flow.recent(); !current.since.Equal(since) || events[len(events)-1].ID <= last[len(last)-1].ID {
		t.Fatal("the live numbers started over")
	}
	visit.Close()
	eventually(t, "the earlier connection to end", func() bool { return n.relay.spares() == 0 })
	if err := echo(address, []byte("direct only")); err != nil {
		t.Fatal(err)
	}
}

func TestStaysOnTheFallbackWhileDirectIsBlocked(t *testing.T) {
	n, gate := startGated(t)
	node := n.join("alice")
	quickMoves(node)
	n.run(node)
	address := n.approved(node, "alice", echoServer(t))
	eventually(t, "the fallback", func() bool { return isFallback(lineOf(node)) })
	n.relay.mu.Lock()
	before := n.relay.sessions["alice"]
	n.relay.mu.Unlock()
	tried := gate.tried.Load()
	for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err := echo(address, []byte("visit")); err != nil {
			t.Fatal(err)
		}
	}
	if gate.tried.Load() == tried {
		t.Fatal("never looked for a direct connection")
	}
	n.relay.mu.Lock()
	defer n.relay.mu.Unlock()
	if n.relay.sessions["alice"] != before || len(n.relay.spare) != 0 || !isFallback(lineOf(node)) {
		t.Fatal("the fallback connection was disturbed")
	}
}

func TestRevokeClosesSpareConnections(t *testing.T) {
	n, gate := startGated(t)
	node := n.join("alice")
	quickMoves(node)
	node.moving.quiet = time.Minute
	result := n.run(node)
	eventually(t, "the fallback", func() bool { return isFallback(lineOf(node)) })
	gate.open.Store(true)
	eventually(t, "the move", func() bool { return lineOf(node) == gate.address && n.relay.spares() == 1 })
	n.relay.mu.Lock()
	var earlier *session
	for earlier = range n.relay.spare {
	}
	n.relay.mu.Unlock()
	if err := n.relay.Revoke("alice"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-earlier.connection.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a removed computer kept a connection")
	}
	if err := <-result; err != ErrRemoved {
		t.Fatal(err)
	}
}

func TestUnsteadyDirectConnectionsAreTriedLessOften(t *testing.T) {
	timing := moveTiming{first: time.Minute, longest: 5 * time.Minute, steady: 10 * time.Minute}
	l := newLine(timing)
	endpoints := []string{"https://a", "b:1"}
	wait := func() time.Duration { return time.Duration(l.wait.Load()) }
	for _, want := range []time.Duration{2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute} {
		l.moved()
		if !l.ended(false) || wait() != want || l.order(endpoints)[0] != "https://a" {
			t.Fatal(wait(), want, l.order(endpoints))
		}
	}
	// The fallback fails as well: direct is next again.
	if l.ended(false) || l.order(endpoints)[0] != "b:1" {
		t.Fatal("stuck on the fallback")
	}
	// The relay restarts: that says nothing about the line.
	l.moved()
	if l.ended(true) || wait() != 5*time.Minute || l.order(endpoints)[0] != "b:1" {
		t.Fatal("blamed the line for a restart")
	}
	l.movedAt = time.Now().Add(-11 * time.Minute)
	if l.ended(false) || wait() != time.Minute {
		t.Fatal("a steady connection was not forgiven")
	}
}

func TestPagesKeepOpeningDuringAMove(t *testing.T) {
	n, _, visitors := startPages(t)
	n.stop()
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n.config.Fallback = reserved.Addr().String()
	reserved.Close()
	gate := newUDPGate(t, n.config.Listen)
	n.config.Endpoints = []string{gate.address, "http://" + n.config.Fallback}
	n.start()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "my page") }))
	defer site.Close()
	node := n.join("alice")
	quickMoves(node)
	n.run(node)
	target := site.Listener.Addr().String()
	if _, err := node.Share("web", target, false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the share", func() bool { return n.shareState("alice", "web") == "pending" })
	if _, err := n.relay.Approve("alice", "web", target, AccessPeople, 0, time.Hour); err != nil {
		t.Fatal(err)
	}
	friend, secret, _ := n.visitor(visitors, "Li Lei")
	if state := friend.state("/.pillars/open", secret); state != "open" {
		t.Fatal(state)
	}
	visit := func() {
		t.Helper()
		if status, body, _ := friend.do("GET", "/", ""); status != 200 || body != "my page" {
			t.Fatal(status, body)
		}
	}
	visit()
	gate.open.Store(true)
	// Visits without a pause: a kept connection must not hold them on the fallback.
	for deadline := time.Now().Add(20 * time.Second); lineOf(node) != gate.address || n.relay.spares() != 0; {
		if time.Now().After(deadline) {
			t.Fatal("still using the fallback", lineOf(node), n.relay.spares())
		}
		visit()
	}
	visit()
}

func TestReturnsToTheFallbackWhenDirectBreaks(t *testing.T) {
	n, gate := startGated(t)
	node := n.join("alice")
	quickMoves(node)
	n.run(node)
	address := n.approved(node, "alice", echoServer(t))
	eventually(t, "the fallback", func() bool { return isFallback(lineOf(node)) })
	gate.open.Store(true)
	eventually(t, "the move", func() bool { return lineOf(node) == gate.address })
	gate.open.Store(false)
	for deadline := time.Now().Add(40 * time.Second); !isFallback(lineOf(node)); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("did not return to the fallback")
		}
	}
	if err := echo(address, []byte("back")); err != nil {
		t.Fatal(err)
	}
}
