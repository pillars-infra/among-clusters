package edgenode

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/quic-go/quic-go"
)

// Some networks let only web traffic out. There the same QUIC packets travel as
// WebSocket messages. QUIC still encrypts and authenticates end to end, so what
// handles the outer connection, such as a company proxy, can neither read the
// traffic nor pose as the relay or as a computer.

const (
	packetQueue   = 512              // packets waiting for one slow connection; more are dropped, as UDP would
	maxPacket     = 2048             // larger than any QUIC packet we send
	maxStrangers  = 256              // connections that have not proved who they are
	strangerLimit = 15 * time.Second // and how long they may take
)

// isFallback tells https://HOST/PATH from HOST:PORT.
func isFallback(endpoint string) bool { return strings.Contains(endpoint, "://") }

func checkEndpoint(endpoint string) error {
	if !isFallback(endpoint) {
		_, _, err := net.SplitHostPort(endpoint)
		return err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	if (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("must be HOST:PORT, or https://HOST/PATH for the fallback")
	}
	return nil
}

// directFirst drops duplicates and puts the slower fallback addresses last.
func directFirst(endpoints []string) []string {
	var ordered []string
	for _, endpoint := range endpoints {
		if !slices.Contains(ordered, endpoint) {
			ordered = append(ordered, endpoint)
		}
	}
	slices.SortStableFunc(ordered, func(a, b string) int {
		rank := map[bool]int{true: 1}
		return cmp.Compare(rank[isFallback(a)], rank[isFallback(b)])
	})
	return ordered
}

// dialRelay connects directly or through the fallback. Call hangUp after closing
// the connection.
func dialRelay(ctx context.Context, endpoint string, config *tls.Config) (connection *quic.Conn, hangUp func(), err error) {
	if !isFallback(endpoint) {
		connection, err = quic.DialAddr(ctx, endpoint, config, quicClientConfig())
		return connection, func() {}, err
	}
	opening, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The default client honours HTTPS_PROXY, which such networks often need.
	socket, response, err := websocket.Dial(opening, endpoint, nil)
	if err != nil {
		if response != nil {
			return nil, nil, fmt.Errorf("the fallback address answered %s", response.Status)
		}
		return nil, nil, err
	}
	packets := newPacketHub()
	peer := packets.add(socket)
	go func() {
		<-peer.gone
		packets.Close() // tells QUIC at once instead of after its idle timeout
	}()
	if connection, err = quic.Dial(ctx, packets, peer.address, config, quicClientConfig()); err != nil {
		packets.Close()
		return nil, nil, err
	}
	return connection, func() { packets.Close() }, nil
}

type packetAddress string

func (packetAddress) Network() string  { return "websocket" }
func (a packetAddress) String() string { return string(a) }

type packet struct {
	data []byte
	from net.Addr
}

type packetPeer struct {
	address  packetAddress
	outgoing chan []byte
	known    bool // guarded by packetHub.mu
	leave    func()
	gone     chan struct{} // closed when the connection has ended
}

// packetHub is a net.PacketConn whose packets arrive over WebSockets.
type packetHub struct {
	mu       sync.Mutex
	peers    map[string]*packetPeer
	next     int
	incoming chan packet
	wake     chan struct{}
	closed   chan struct{}
	once     sync.Once
}

func newPacketHub() *packetHub {
	return &packetHub{peers: map[string]*packetPeer{}, incoming: make(chan packet, packetQueue), wake: make(chan struct{}, 1), closed: make(chan struct{})}
}

func (h *packetHub) add(socket *websocket.Conn) *packetPeer {
	socket.SetReadLimit(maxPacket)
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	h.next++
	peer := &packetPeer{address: packetAddress("fallback-" + strconv.Itoa(h.next)), outgoing: make(chan []byte, packetQueue), leave: cancel, gone: make(chan struct{})}
	h.peers[peer.address.String()] = peer
	h.mu.Unlock()

	written := make(chan struct{})
	go func() {
		defer close(written)
		defer cancel()
		write := func(data []byte) error {
			limited, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			return socket.Write(limited, websocket.MessageBinary, data)
		}
		for {
			select {
			case data := <-peer.outgoing:
				if write(data) != nil {
					return
				}
			case <-ctx.Done():
				// What is queued may be the reason for closing.
				for {
					select {
					case data := <-peer.outgoing:
						if write(data) != nil {
							return
						}
					default:
						return
					}
				}
			}
		}
	}()
	go func() {
		defer close(peer.gone)
		reading, stop := context.WithCancel(context.Background())
		defer stop()
		go func() { <-written; stop() }()
		for {
			kind, data, err := socket.Read(reading)
			if err != nil || kind != websocket.MessageBinary {
				break
			}
			select {
			case h.incoming <- packet{data, peer.address}:
			case <-h.closed:
			}
		}
		cancel()
		<-written
		_ = socket.CloseNow()
		h.mu.Lock()
		delete(h.peers, peer.address.String())
		h.mu.Unlock()
	}()
	return peer
}

func (h *packetHub) peer(address net.Addr) *packetPeer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.peers[address.String()]
}

// keep lifts the time limit for a peer that proved who it is.
func (h *packetHub) keep(address net.Addr) {
	if peer := h.peer(address); peer != nil {
		h.mu.Lock()
		peer.known = true
		h.mu.Unlock()
	}
}

// drop ends a peer once its last packets are out.
func (h *packetHub) drop(address net.Addr) {
	if peer := h.peer(address); peer != nil {
		time.AfterFunc(time.Second, peer.leave)
	}
}

func (h *packetHub) strangers() (count int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, peer := range h.peers {
		if !peer.known {
			count++
		}
	}
	return count
}

// ServeHTTP admits computers. Who they are is settled inside, by QUIC.
func (h *packetHub) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if h.strangers() >= maxStrangers {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	socket, err := websocket.Accept(w, request, nil)
	if err != nil {
		return // already answered
	}
	peer := h.add(socket)
	limit := time.AfterFunc(strangerLimit, func() {
		h.mu.Lock()
		known := peer.known
		h.mu.Unlock()
		if !known {
			peer.leave()
		}
	})
	defer limit.Stop()
	select {
	case <-peer.gone:
	case <-h.closed:
	}
}

func (h *packetHub) ReadFrom(buffer []byte) (int, net.Addr, error) {
	select {
	case item := <-h.incoming:
		return copy(buffer, item.data), item.from, nil
	case <-h.wake:
		return 0, nil, os.ErrDeadlineExceeded
	case <-h.closed:
		return 0, nil, net.ErrClosed
	}
}

func (h *packetHub) WriteTo(data []byte, to net.Addr) (int, error) {
	select {
	case <-h.closed:
		return 0, net.ErrClosed
	default:
	}
	if peer := h.peer(to); peer != nil {
		select {
		case peer.outgoing <- slices.Clone(data):
		default: // full: QUIC notices the loss and slows down
		}
	}
	return len(data), nil
}

// Close sends what is queued, for at most a second, and ends every connection.
func (h *packetHub) Close() error {
	h.once.Do(func() {
		close(h.closed)
		h.mu.Lock()
		peers := make([]*packetPeer, 0, len(h.peers))
		for _, peer := range h.peers {
			peers = append(peers, peer)
		}
		h.mu.Unlock()
		for _, peer := range peers {
			peer.leave()
		}
		limit := time.After(time.Second)
		for _, peer := range peers {
			select {
			case <-peer.gone:
			case <-limit:
				return
			}
		}
	})
	return nil
}

func (h *packetHub) LocalAddr() net.Addr { return packetAddress("fallback") }

// SetReadDeadline is only used by QUIC to interrupt a pending read.
func (h *packetHub) SetReadDeadline(at time.Time) error {
	if at.IsZero() {
		select {
		case <-h.wake:
		default:
		}
		return nil
	}
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return nil
}
func (h *packetHub) SetWriteDeadline(time.Time) error { return nil }
func (h *packetHub) SetDeadline(at time.Time) error   { return h.SetReadDeadline(at) }

// fallback accepts computers through a web server next to the direct listener.
type fallback struct {
	packets   *packetHub
	transport *quic.Transport
	listener  *quic.Listener
	web       net.Listener
}

func openFallback(address string, tlsConfig *tls.Config, config *quic.Config) (*fallback, error) {
	web, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	f := &fallback{packets: newPacketHub(), web: web}
	f.transport = &quic.Transport{Conn: f.packets}
	if f.listener, err = f.transport.Listen(tlsConfig, config); err != nil {
		web.Close()
		return nil, err
	}
	return f, nil
}

func (f *fallback) serve() error {
	server := &http.Server{Handler: f.packets, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10}
	return server.Serve(f.web)
}

func (f *fallback) close() {
	f.web.Close()
	f.listener.Close()
	f.packets.Close()
	f.transport.Close()
}
