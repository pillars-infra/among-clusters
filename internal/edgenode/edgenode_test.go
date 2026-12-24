package edgenode

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return time.Now().Add(c.offset) }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

var nextPort atomic.Int32

// freePorts returns a TCP port below the range systems hand out for port 0. Otherwise
// an echo server started later in the test could get the port that must stay closed.
func freePorts(t *testing.T) (udp string, tcp int) {
	t.Helper()
	packet, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer packet.Close()
	for range 100 {
		tcp = 20000 + (os.Getpid()*97+int(nextPort.Add(1)))%10000
		if listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", itoa(tcp))); err == nil {
			listener.Close()
			return packet.LocalAddr().String(), tcp
		}
	}
	t.Fatal("no free TCP port")
	return
}

type network struct {
	t         *testing.T
	relay     *Relay
	clock     *clock
	directory string
	config    RelayConfig
	stop      func()
}

func startNetwork(t *testing.T) *network {
	udp, tcp := freePorts(t)
	n := &network{t: t, clock: &clock{}, directory: t.TempDir()}
	n.config = RelayConfig{Directory: n.directory, TrustDomain: "test.example", Listen: udp, Endpoints: []string{udp},
		PublishHost: "127.0.0.1", PublishFrom: tcp, PublishTo: tcp, now: n.clock.now}
	n.start()
	t.Cleanup(func() { n.stop() })
	return n
}
func (n *network) start() {
	n.t.Helper()
	relay, err := NewRelay(n.config)
	if err != nil {
		n.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = relay.Serve(ctx) }()
	n.relay, n.stop = relay, func() { cancel(); <-done }
}
func (n *network) invite(name string) string {
	n.t.Helper()
	result, err := n.relay.Invite(name, time.Hour)
	if err != nil {
		n.t.Fatal(err)
	}
	return result.Code
}
func (n *network) join(name string) *Node {
	n.t.Helper()
	node := OpenNode(n.t.TempDir())
	node.poll, node.heartbeat = 20*time.Millisecond, 200*time.Millisecond
	if joined, err := node.Join(context.Background(), n.invite(name)); err != nil || joined != name {
		n.t.Fatal(joined, err)
	}
	return node
}
func (n *network) run(node *Node) (result chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	result = make(chan error, 1)
	finished := make(chan struct{})
	go func() { defer close(finished); result <- node.Run(ctx) }()
	n.t.Cleanup(func() { cancel(); <-finished })
	return result
}
func (n *network) shareState(node, share string) string {
	for _, view := range n.relay.Nodes() {
		for _, item := range view.Shares {
			if view.Name == node && item.Name == share {
				return item.State
			}
		}
	}
	return ""
}
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}
func echoServer(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				_, _ = io.Copy(connection, connection)
				_ = connection.(*net.TCPConn).CloseWrite()
			}()
		}
	}()
	return listener.Addr().String()
}

// echo proves a full round trip, not merely an accepted TCP connection.
func echo(address string, payload []byte) error {
	connection, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		return err
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	go func() { _, _ = connection.Write(payload); _ = connection.(*net.TCPConn).CloseWrite() }()
	reply, err := io.ReadAll(connection)
	if err != nil {
		return err
	}
	if !bytes.Equal(reply, payload) {
		return errors.New("payload was not returned")
	}
	return nil
}
func open(t *testing.T, address string) net.Conn {
	t.Helper()
	connection, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err = connection.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(connection, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	return connection
}
func requireClosed(t *testing.T, connection net.Conn) {
	t.Helper()
	_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := connection.Read(make([]byte, 1))
	var timeout net.Error
	if err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		t.Fatalf("an open connection survived: %v", err)
	}
}
func (n *network) approved(node *Node, name, target string) string {
	n.t.Helper()
	if _, err := node.Share("web", target, false, false); err != nil {
		n.t.Fatal(err)
	}
	eventually(n.t, "share request", func() bool { return n.shareState(name, "web") == "pending" })
	grant, err := n.relay.Approve(name, "web", target, "", 0, time.Hour)
	if err != nil {
		n.t.Fatal(err)
	}
	address := net.JoinHostPort("127.0.0.1", itoa(grant.Port))
	if err = echo(address, []byte("hello")); err != nil {
		n.t.Fatal(err)
	}
	return address
}
func itoa(value int) string { return (&net.TCPAddr{Port: value}).String()[1:] }

func TestBothSidesMustAgreeBeforeTrafficFlows(t *testing.T) {
	n := startNetwork(t)
	target := echoServer(t)
	node := n.join("alice")
	n.run(node)
	eventually(t, "connection", func() bool { v := n.relay.Nodes(); return len(v) == 1 && v[0].Online })
	if _, err := n.relay.Approve("alice", "web", target, "", 0, time.Hour); err == nil {
		t.Fatal("operator published something the owner never offered")
	}
	address := net.JoinHostPort("127.0.0.1", itoa(n.config.PublishFrom))
	if _, err := node.Share("web", target, false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "share request", func() bool { return n.shareState("alice", "web") == "pending" })
	if echo(address, []byte("early")) == nil {
		t.Fatal("reachable before approval")
	}
	if _, err := n.relay.Approve("alice", "web", "127.0.0.1:1", "", 0, time.Hour); err == nil {
		t.Fatal("approved a target other than the reviewed one")
	}
	if _, err := n.relay.Approve("alice", "web", target, "", 0, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := echo(address, bytes.Repeat([]byte("0123456789abcdef"), 1<<18)); err != nil { // 4 MiB each way
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for range 40 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := echo(address, []byte("parallel")); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	eventually(t, "owner sees approval", func() bool {
		view, err := node.View()
		return err == nil && view.Status.State == "connected" && len(view.Status.Shares) == 1 && view.Status.Shares[0].State == "approved"
	})
}

func TestInvitationIsSingleUseTimeLimitedAndPinned(t *testing.T) {
	n := startNetwork(t)
	code := n.invite("alice")
	invite, err := ParseInvite(code)
	if err != nil {
		t.Fatal(err)
	}
	wrong := invite
	if wrong.Authority, _, err = newAuthority("test.example", time.Now()); err != nil {
		t.Fatal(err)
	}
	encoded, _ := wrong.Encode()
	if _, err = OpenNode(t.TempDir()).Join(context.Background(), encoded); err == nil || !strings.Contains(err.Error(), "unknown authority") {
		t.Fatalf("accepted a relay with another identity: %v", err)
	}
	first := OpenNode(t.TempDir())
	if _, err = first.Join(context.Background(), code); err != nil {
		t.Fatal(err)
	}
	if _, err = OpenNode(t.TempDir()).Join(context.Background(), code); err == nil {
		t.Fatal("invitation worked on a second computer")
	}
	// A lost reply leaves the key without a certificate; the same computer may retry.
	member, err := first.membership()
	if err != nil {
		t.Fatal(err)
	}
	member.CertificatePEM = nil
	if err = writePrivate(first.file("identity.json"), member); err != nil {
		t.Fatal(err)
	}
	if _, err = first.Join(context.Background(), code); err != nil {
		t.Fatalf("retry after a lost reply: %v", err)
	}
	if _, err = n.relay.Invite("alice", time.Hour); err == nil {
		t.Fatal("a second invitation could replace a connected computer")
	}
	late := n.invite("bob")
	n.clock.advance(2 * time.Hour)
	if _, err = OpenNode(t.TempDir()).Join(context.Background(), late); err == nil {
		t.Fatal("expired invitation accepted")
	}
	for _, damaged := range []string{"", "hello", code[:len(code)-20], "amn1.%%%"} {
		if _, err = ParseInvite(damaged); err == nil {
			t.Fatalf("accepted damaged code %q", damaged)
		}
	}
}

func TestWithdrawExpiryAndTargetChangeCutLiveConnections(t *testing.T) {
	n := startNetwork(t)
	target := echoServer(t)
	node := n.join("alice")
	n.run(node)

	address := n.approved(node, "alice", target)
	live := open(t, address)
	if err := n.relay.Withdraw("alice", "web"); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, live)

	address = n.approved(node, "alice", target)
	live = open(t, address)
	n.clock.advance(2 * time.Hour)
	requireClosed(t, live)
	eventually(t, "expired approval", func() bool { return echo(address, []byte("late")) != nil && n.shareState("alice", "web") == "pending" })

	address = n.approved(node, "alice", target)
	live = open(t, address)
	other := echoServer(t)
	if _, err := node.Share("web", other, false, false); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, live)
	eventually(t, "changed target needs a new approval", func() bool { return n.shareState("alice", "web") == "changed" })
	if echo(address, []byte("moved")) == nil {
		t.Fatal("approval followed the share to another target")
	}
	if _, err := n.relay.Approve("alice", "web", other, "", 0, time.Hour); err != nil {
		t.Fatal(err)
	}
	live = open(t, address)
	if err := node.Unshare("web"); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, live)
}

func TestRevokedComputerIsCutOffAndCannotReturn(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	result := n.run(node)
	live := open(t, n.approved(node, "alice", echoServer(t)))
	if err := n.relay.Revoke("alice"); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, live)
	select {
	case err := <-result:
		if !errors.Is(err, ErrRemoved) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("computer kept running after removal")
	}
	if err := node.Run(context.Background()); !errors.Is(err, ErrRemoved) {
		t.Fatalf("old certificate reconnected: %v", err)
	}
	// Reusing the name must not revive the old key.
	n.join("alice")
	if err := node.Run(context.Background()); !errors.Is(err, ErrRemoved) {
		t.Fatalf("old key took over the re-invited name: %v", err)
	}
}

func TestOwnerCanStopLeaveAndRecoverAfterRelayRestart(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	result := n.run(node)
	address := n.approved(node, "alice", echoServer(t))

	n.stop()
	n.start()
	eventually(t, "approval restored after restart", func() bool { return echo(address, []byte("again")) == nil })

	live := open(t, address)
	if err := node.Stop(); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, live)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	result = n.run(node)
	eventually(t, "resume", func() bool { return echo(address, []byte("resume")) == nil })
	if err := node.Leave(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(node.directory)
	if err != nil || len(files) != 0 {
		t.Fatalf("leave left files behind: %v %v", files, err)
	}
}

// A relay that was taken over still cannot reach anything the owner did not list.
func TestComputerRefusesTargetsItsOwnerDidNotList(t *testing.T) {
	n := startNetwork(t)
	target, private := echoServer(t), echoServer(t)
	node := n.join("alice")
	n.run(node)
	address := n.approved(node, "alice", target)
	n.relay.mu.Lock()
	n.relay.sessions["alice"].shares["web"] = private
	grant := n.relay.publications["alice/web"].grant
	n.relay.mu.Unlock()
	grant.Target = private
	if err := n.relay.store.putGrant(grant); err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	go n.relay.forward(context.Background(), server, grant)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Fatal("the computer opened a target its owner did not list")
	}
	_ = address
}

func TestTargets(t *testing.T) {
	for input, want := range map[string]string{"3000": "127.0.0.1:3000", "localhost:80": "127.0.0.1:80", "[::1]:80": "[::1]:80", "127.0.0.1:0080": "127.0.0.1:80"} {
		if got, err := ParseTarget(input, false); err != nil || got != want {
			t.Errorf("%s: %s %v", input, got, err)
		}
	}
	for _, input := range []string{"", "0", "70000", "-1", "192.168.1.5:80", "8.8.8.8:53", "169.254.169.254:80", "0.0.0.0:80", "example.com:80", "[fe80::1%eth0]:80"} {
		if got, err := ParseTarget(input, false); err == nil {
			t.Errorf("%q accepted as %s", input, got)
		}
	}
	for _, input := range []string{"8.8.8.8:53", "169.254.169.254:80", "0.0.0.0:80", "224.0.0.1:80", "[::ffff:8.8.8.8]:80", "[2001:4860:4860::8888]:443"} {
		if got, err := ParseTarget(input, true); err == nil {
			t.Errorf("--allow-lan accepted %q as %s", input, got)
		}
	}
	if got, err := ParseTarget("192.168.1.5:80", true); err != nil || got != "192.168.1.5:80" {
		t.Error(got, err)
	}
}

func TestParallelCommandsLoseNothing(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	var wait sync.WaitGroup
	for i := range 20 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := node.Share("s"+itoa(i+1), itoa(3000+i), false, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	if view, err := node.View(); err != nil || len(view.Shares) != 20 {
		t.Fatal(len(view.Shares), err)
	}
}

func TestSensitiveServicesNeedExplicitConfirmation(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	if _, err := node.Share("ssh", "22", false, false); err == nil {
		t.Fatal("SSH shared without confirmation")
	}
	if _, err := node.Share("ssh", "22", false, true); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateFilesAndRenewal(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	if runtime.GOOS != "windows" {
		for _, path := range []string{node.file("identity.json"), filepath.Join(n.directory, "relay.json")} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatal(path, info, err)
			}
		}
	}
	// Replace the certificate with one close to expiry and expect a fresh one.
	member, err := node.membership()
	if err != nil {
		t.Fatal(err)
	}
	der, err := issue(n.relay.store.authority, n.relay.store.state.AuthorityKey, spiffe("test.example", nodePath+"alice"),
		member.PrivateKey.Public().(ed25519.PublicKey), 2, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	member.CertificatePEM = certificatePEM(der)
	if err = writePrivate(node.file("identity.json"), member); err != nil {
		t.Fatal(err)
	}
	n.run(node)
	eventually(t, "renewed certificate", func() bool {
		current, err := node.membership()
		if err != nil {
			return false
		}
		leaf, err := parseCertificatePEM(current.CertificatePEM)
		return err == nil && time.Until(leaf.NotAfter) > 80*24*time.Hour
	})
}

func TestOperatorSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the relay runs on Linux")
	}
	n := startNetwork(t)
	// macOS limits socket paths to 104 bytes, which its test directories exceed.
	short, err := os.MkdirTemp("/tmp", "relay")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(short)
	n.relay.config.Directory = short
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = n.relay.ServeAdmin(ctx) }()
	eventually(t, "socket", func() bool { _, err := CallAdmin(ctx, short, "nodes", AdminRequest{}); return err == nil })
	if info, err := os.Stat(filepath.Join(short, adminSocket)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
	if raw, err := CallAdmin(ctx, short, "invite", AdminRequest{Node: "alice", TTLSeconds: 60}); err != nil || !bytes.Contains(raw, []byte(invitePrefix)) {
		t.Fatal(string(raw), err)
	}
	if _, err := CallAdmin(ctx, short, "invite", AdminRequest{Node: "Not Valid", TTLSeconds: 60}); err == nil {
		t.Fatal("invalid name accepted")
	}
}
