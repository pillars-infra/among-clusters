package edgenode

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// blockedUDP is an address where nothing answers, as if UDP were dropped.
func blockedUDP(t *testing.T) string {
	socket, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	return socket.LocalAddr().String()
}

func startFallback(t *testing.T) *network {
	udp, tcp := freePorts(t)
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	web := reserved.Addr().String()
	reserved.Close()
	n := &network{t: t, clock: &clock{}, directory: t.TempDir()}
	n.config = RelayConfig{Directory: n.directory, TrustDomain: "test.example", Listen: udp, Fallback: web,
		Endpoints: []string{"http://" + web + "/tunnel", blockedUDP(t)}, PublishHost: "127.0.0.1", PublishFrom: tcp, PublishTo: tcp, now: n.clock.now}
	n.start()
	t.Cleanup(func() { n.stop() })
	return n
}

func TestFallbackCarriesEverythingWhenUDPIsBlocked(t *testing.T) {
	n := startFallback(t)
	node := n.join("alice")
	n.run(node)
	address := n.approved(node, "alice", echoServer(t))
	var view LocalView
	var err error
	// The test's short heartbeat makes a status look old after 0.6 s, which a
	// slow disk can take to save the next one.
	eventually(t, "a connection through the fallback", func() bool {
		view, err = node.View()
		return err == nil && isFallback(view.Status.Endpoint)
	})
	if err = echo(address, []byte(strings.Repeat("0123456789abcdef", 200_000))); err != nil {
		t.Fatal(err)
	}
	if n.relay.fallback.packets.strangers() != 0 {
		t.Fatal("a signed-in computer still counts as a stranger")
	}
	if err = n.relay.Revoke("alice"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the computer to learn why it was cut off", func() bool {
		view, err = node.View()
		return err == nil && view.Status.State == "removed"
	})
	eventually(t, "the connection to be released", func() bool {
		n.relay.fallback.packets.mu.Lock()
		defer n.relay.fallback.packets.mu.Unlock()
		return len(n.relay.fallback.packets.peers) == 0
	})
}

func TestFallbackRefusesBrowsersAndGarbage(t *testing.T) {
	n := startFallback(t)
	address := n.relay.config.Endpoints[0]
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUpgradeRequired {
		t.Fatal(response.StatusCode)
	}
	if _, _, err = websocket.Dial(ctx, address, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://elsewhere.example"}}}); err == nil {
		t.Fatal("a web page could open the fallback")
	}
	socket, _, err := websocket.Dial(ctx, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	for range 100 {
		_ = socket.Write(ctx, websocket.MessageBinary, []byte("not a packet"))
	}
	_ = socket.Write(ctx, websocket.MessageBinary, make([]byte, maxPacket+1))
	if _, _, err = socket.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("an oversized message was accepted", err)
	}
	// Others are not affected.
	n.run(n.join("alice"))
	eventually(t, "a real computer", func() bool { return len(n.relay.Nodes()) == 1 && n.relay.Nodes()[0].Online })
}

func TestComputersLearnTheFallbackLater(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	n.run(node)
	invited := n.config.Endpoints
	n.stop()
	reserved, _ := net.Listen("tcp", "127.0.0.1:0")
	n.config.Fallback = reserved.Addr().String()
	reserved.Close()
	n.config.Endpoints = append(slices.Clone(invited), "http://"+n.config.Fallback)
	n.start()
	eventually(t, "the new address", func() bool {
		member, err := node.membership()
		return err == nil && slices.Equal(member.Learned, n.config.Endpoints) && slices.Equal(member.Endpoints, invited)
	})
}

func TestEndpointRules(t *testing.T) {
	for endpoint, ok := range map[string]bool{"relay.example:8444": true, "192.0.2.1:8444": true, "https://relay.example/tunnel": true, "http://192.0.2.1:80": true,
		"relay.example": false, "ftp://relay.example": false, "https://": false, "https://user:secret@relay.example": false, "https://relay.example/?a=b": false} {
		if err := checkEndpoint(endpoint); (err == nil) != ok {
			t.Error(endpoint, err)
		}
	}
	if got := directFirst([]string{"https://a", "b:1", "https://a", "c:1"}); !slices.Equal(got, []string{"b:1", "c:1", "https://a"}) {
		t.Error(got)
	}
	for _, config := range []RelayConfig{{Fallback: "127.0.0.1:0", Endpoints: []string{"a:1"}}, {Endpoints: []string{"a:1", "https://a"}}} {
		config.Directory, config.TrustDomain, config.Listen, config.PublishFrom, config.PublishTo = t.TempDir(), "test.example", "127.0.0.1:0", 1, 2
		if _, err := NewRelay(config); err == nil {
			t.Error("accepted half a fallback", config.Endpoints)
		}
	}
}
