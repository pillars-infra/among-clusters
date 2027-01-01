package edgenode

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// A computer that had to use the fallback moves to a direct connection when one
// works. Both are open during the move, so no visit is cut off.

type moveTiming struct {
	first, longest time.Duration // wait before looking for a direct connection
	trials         int           // answers in a row that show it is steady
	between        time.Duration
	answer         time.Duration // how long one may take
	steady         time.Duration // a direct connection that breaks sooner was not worth it
	quiet          time.Duration // how long the earlier connection must be unused
}

var defaultMoveTiming = moveTiming{first: time.Minute, longest: 30 * time.Minute, trials: 5, between: 3 * time.Second,
	answer: 2 * time.Second, steady: 10 * time.Minute, quiet: 30 * time.Second}

// line remembers, while the program runs, how well direct connections worked.
type line struct {
	timing       moveTiming
	wait         atomic.Int64 // before the next look; read and written by seekDirect too
	movedAt      time.Time    // zero unless this session moved
	fallbackOnce bool         // the last move did not last
}

func newLine(timing moveTiming) *line {
	l := &line{timing: timing}
	l.wait.Store(int64(timing.first))
	return l
}

func (l *line) later() {
	l.wait.Store(min(l.wait.Load()*2, int64(l.timing.longest)))
}

func (l *line) moved() { l.movedAt = time.Now() }

// order lists the addresses to dial: direct ones first, except after a move that
// did not last.
func (l *line) order(endpoints []string) []string {
	ordered := directFirst(endpoints)
	if l.fallbackOnce {
		if i := slices.IndexFunc(ordered, isFallback); i > 0 {
			ordered = append(slices.Clone(ordered[i:]), ordered[:i]...)
		}
	}
	return ordered
}

// ended judges a session that is over. It reports whether the direct connection it
// had moved to broke too soon. A relay that closes it on purpose says nothing
// about the line.
func (l *line) ended(onPurpose bool) (tooSoon bool) {
	movedAt := l.movedAt
	l.movedAt, l.fallbackOnce = time.Time{}, false
	switch {
	case movedAt.IsZero() || onPurpose:
	case time.Since(movedAt) < l.timing.steady:
		l.later()
		l.fallbackOnce = true
	default:
		l.wait.Store(int64(l.timing.first))
	}
	return l.fallbackOnce
}

type relayConnection struct {
	*quic.Conn
	endpoint string
	hangUp   func()
}

func (c *relayConnection) close() {
	c.CloseWithError(closeNormal, "")
	c.hangUp()
}

// seekDirect hands over one direct connection that proved steady.
func (n *Node) seekDirect(ctx context.Context, member membership, line *line, found chan<- *relayConnection) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(line.wait.Load())):
		}
		// Read again: the certificate or the addresses may be newer.
		current, err := n.membership()
		if err != nil || !current.PrivateKey.Equal(member.PrivateKey) {
			return
		}
		for _, endpoint := range directFirst(append(slices.Clone(current.Endpoints), current.Learned...)) {
			if isFallback(endpoint) {
				break
			}
			connection, err := n.tryDirect(ctx, current, endpoint)
			if err != nil {
				n.Log.Debug("no steady direct connection", "endpoint", endpoint, "error", err)
				continue
			}
			select {
			case found <- connection:
			case <-ctx.Done():
				connection.close()
			}
			return
		}
		if ctx.Err() != nil {
			return
		}
		line.later()
	}
}

func (n *Node) tryDirect(ctx context.Context, member membership, endpoint string) (*relayConnection, error) {
	config, _, err := sessionTLS(member, moveALPN)
	if err != nil {
		return nil, err
	}
	dialed, hangUp, err := dialRelay(ctx, endpoint, config)
	if err != nil {
		return nil, err
	}
	connection := &relayConnection{Conn: dialed, endpoint: endpoint, hangUp: hangUp}
	for trial := range n.moving.trials {
		if trial > 0 {
			select {
			case <-ctx.Done():
				connection.close()
				return nil, ctx.Err()
			case <-time.After(n.moving.between):
			}
		}
		answer, cancel := context.WithTimeout(ctx, n.moving.answer)
		_, err = syncOnce(answer, dialed, syncRequest{Shares: []Share{}, Trial: true})
		cancel()
		if err != nil {
			connection.close()
			return nil, err
		}
	}
	return connection, nil
}

// finish closes the earlier connection once nothing has used it for a while, so
// a visit that the relay started just before the move is not cut off either.
func (n *Node) finish(ctx context.Context, earlier *relayConnection, active *activeStreams) {
	defer earlier.close()
	for unused := time.Now(); time.Since(unused) < n.moving.quiet; {
		if active.using(earlier.Conn) {
			unused = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-earlier.Context().Done():
			return
		case <-time.After(min(n.poll, n.moving.quiet)):
		}
	}
}
