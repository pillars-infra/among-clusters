package edgenode

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// Version is set at build time for released binaries.
var Version = "dev"

type membership struct {
	Node           string             `json:"node"`
	Endpoints      []string           `json:"endpoints"`         // from the invitation
	Learned        []string           `json:"learned,omitempty"` // from the relay, tried as well
	Authority      []byte             `json:"authority"`         // relay CA certificate, DER
	PrivateKey     ed25519.PrivateKey `json:"privateKey"`
	CertificatePEM []byte             `json:"certificatePem,omitempty"`
	TokenSHA256    string             `json:"tokenSha256"`       // recognises a retry of the same invitation
	Account        string             `json:"account,omitempty"` // who signed in to connect it; empty with an invitation
}

// NodeStatus is written by the running process for the status command.
type NodeStatus struct {
	State     string        `json:"state"` // connected, connecting, removed or stopped
	Message   string        `json:"message,omitempty"`
	Endpoint  string        `json:"endpoint,omitempty"`
	UpdatedAt time.Time     `json:"updatedAt"`
	Shares    []ShareStatus `json:"shares,omitempty"`
	// MayPublish: the operator lets this computer open pages to everyone.
	MayPublish bool `json:"mayPublish,omitempty"`
	// MayLook: the operator shows this computer the state of the network.
	MayLook bool `json:"mayLook,omitempty"`
}

type sharesFile struct {
	Shares []Share `json:"shares"`
}

// Node is the owner's side: its private directory is the only source of what
// may be reached on this computer, whatever the relay asks for.
type Node struct {
	directory  string
	Log        *slog.Logger
	poll       time.Duration
	devicePoll time.Duration
	heartbeat  time.Duration
	moving     moveTiming
	web        *http.Client
}

func OpenNode(directory string) *Node {
	return &Node{directory: directory, Log: slog.New(slog.DiscardHandler), poll: time.Second, devicePoll: devicePoll, heartbeat: 10 * time.Second, moving: defaultMoveTiming, web: &http.Client{}}
}

func DefaultNodeDirectory() (string, error) {
	if value := os.Getenv("AMONG_NODE_HOME"); value != "" {
		return value, nil
	}
	base, err := os.UserConfigDir()
	return filepath.Join(base, "among-node"), err
}

func (n *Node) file(name string) string { return filepath.Join(n.directory, name) }

var ErrNotJoined = errors.New("this computer has not joined a network; ask its operator for an invitation code")

func (n *Node) membership() (membership, error) {
	var value membership
	err := readJSON(n.file("identity.json"), &value)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(value.CertificatePEM) == 0) {
		return value, ErrNotJoined
	}
	return value, err
}

func (n *Node) readShares() (sharesFile, error) {
	value := sharesFile{Shares: []Share{}}
	err := readJSON(n.file("shares.json"), &value)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return value, err
}

// updateShares serialises edits, because an assistant may run several commands
// at once and none of them may be lost.
func (n *Node) updateShares(edit func([]Share) ([]Share, error)) error {
	lock := n.file("shares.lock")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		file, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			file.Close()
			break
		}
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > 10*time.Second {
			_ = os.Remove(lock) // left behind by a command that was killed
		} else if time.Now().After(deadline) {
			return fmt.Errorf("another among-node command is still changing the shares: %w", err)
		}
	}
	defer os.Remove(lock)
	current, err := n.readShares()
	if err != nil {
		return err
	}
	if current.Shares, err = edit(current.Shares); err != nil {
		return err
	}
	return writePrivate(n.file("shares.json"), current)
}

func quicClientConfig() *quic.Config {
	return &quic.Config{KeepAlivePeriod: 15 * time.Second, HandshakeIdleTimeout: 5 * time.Second, MaxIncomingStreams: 256, MaxIncomingUniStreams: -1}
}

// clientTLS trusts only the authority from the invitation, never web authorities.
func clientTLS(authorityDER []byte, protocol string) (*tls.Config, error) {
	authority, err := x509.ParseCertificate(authorityDER)
	if err != nil {
		return nil, errors.New("the invitation does not name a valid relay")
	}
	roots := x509.NewCertPool()
	roots.AddCert(authority)
	return &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{protocol}, RootCAs: roots, ServerName: relayServerName}, nil
}

// Join spends an invitation. The private key is created here and never sent.
func (n *Node) Join(ctx context.Context, code string) (string, error) {
	invite, err := ParseInvite(code)
	if err != nil {
		return "", err
	}
	if existing, existingErr := n.membership(); existingErr == nil {
		return "", fmt.Errorf("this computer already joined as %q; run leave first", existing.Node)
	} else if !errors.Is(existingErr, ErrNotJoined) {
		return "", existingErr
	}
	if !time.Now().Before(invite.ExpiresAt) {
		return "", errInvite
	}
	var member membership
	_ = readJSON(n.file("identity.json"), &member)
	if tokenHash := fingerprint([]byte(invite.Token)); member.TokenSHA256 != tokenHash {
		_, private, keyErr := ed25519.GenerateKey(nil)
		if keyErr != nil {
			return "", keyErr
		}
		member = membership{PrivateKey: private, TokenSHA256: tokenHash}
	}
	member.Node, member.Endpoints, member.Authority = invite.Node, invite.Endpoints, invite.Authority
	// Saved before the request so that a lost reply can be retried with the same key.
	if err = writePrivate(n.file("identity.json"), member); err != nil {
		return "", err
	}
	var failures []error
	endpoints := directFirst(invite.Endpoints)
	for _, endpoint := range endpoints {
		response, dialErr := enrollAt(ctx, endpoint, invite, member.PrivateKey.Public().(ed25519.PublicKey))
		if dialErr != nil {
			failures = append(failures, fmt.Errorf("%s: %w", endpoint, dialErr))
			continue
		}
		if response.Error != "" {
			return "", errors.New(response.Error)
		}
		if _, err = parseCertificatePEM(response.CertificatePEM); err != nil {
			return "", err
		}
		member.CertificatePEM = response.CertificatePEM
		if err = writePrivate(n.file("identity.json"), member); err != nil {
			return "", err
		}
		// A new network starts with nothing shared, whatever an older one had.
		return invite.Node, writePrivate(n.file("shares.json"), sharesFile{Shares: []Share{}})
	}
	if slices.ContainsFunc(endpoints, isFallback) {
		return "", fmt.Errorf("cannot reach the network, directly or as web traffic: %w", errors.Join(failures...))
	}
	return "", fmt.Errorf("cannot reach the network (it needs outgoing UDP, which some offices block): %w", errors.Join(failures...))
}

func enrollAt(ctx context.Context, endpoint string, invite Invite, public ed25519.PublicKey) (enrollResponse, error) {
	var response enrollResponse
	config, err := clientTLS(invite.Authority, enrollALPN)
	if err != nil {
		return response, err
	}
	err = exchange(ctx, endpoint, config, enrollRequest{Token: invite.Token, PublicKey: public}, &response)
	return response, err
}

// exchange opens a connection for one question and its answer.
func exchange(ctx context.Context, endpoint string, config *tls.Config, request, response any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	connection, hangUp, err := dialRelay(ctx, endpoint, config)
	if err != nil {
		return err
	}
	defer hangUp()
	defer connection.CloseWithError(closeNormal, "")
	stream, err := connection.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	_ = stream.SetDeadline(deadline)
	if err = writeMessage(stream, request); err != nil {
		return err
	}
	return readMessage(stream, response)
}

func (n *Node) Share(name, target string, allowLAN, confirmSensitive bool) (Share, error) {
	if err := ValidName(name); err != nil {
		return Share{}, err
	}
	if _, err := n.membership(); err != nil {
		return Share{}, err
	}
	target, err := ParseTarget(target, allowLAN)
	if err != nil {
		return Share{}, err
	}
	if service := SensitiveService(target); service != "" && !confirmSensitive {
		return Share{}, fmt.Errorf("port in %s is normally %s and would let other people control this computer; repeat with --confirm-sensitive only if the owner explicitly wants that", target, service)
	}
	share := Share{Name: name, Target: target}
	return share, n.updateShares(func(shares []Share) ([]Share, error) {
		if index := slices.IndexFunc(shares, func(s Share) bool { return s.Name == name }); index >= 0 {
			shares[index] = share
			return shares, nil
		}
		if len(shares) >= maxShares {
			return nil, fmt.Errorf("at most %d services can be shared", maxShares)
		}
		return append(shares, share), nil
	})
}

func (n *Node) Unshare(name string) error {
	if _, err := n.membership(); err != nil {
		return err
	}
	return n.updateShares(func(shares []Share) ([]Share, error) {
		kept := slices.DeleteFunc(slices.Clone(shares), func(s Share) bool { return s.Name == name })
		if len(kept) == len(shares) {
			return nil, fmt.Errorf("%q is not shared", name)
		}
		return kept, nil
	})
}

// Stop asks a running process to disconnect, the same way on every system.
func (n *Node) Stop() error {
	if _, err := n.membership(); err != nil {
		return err
	}
	return writePrivate(n.file("stopped.json"), true)
}

// Stopped tells whether the owner disconnected this computer on purpose.
func (n *Node) Stopped() bool { return n.stopped() }

// Resume takes back an earlier Stop, for a process that starts later.
func (n *Node) Resume() error {
	if err := os.Remove(n.file("stopped.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (n *Node) stopped() bool {
	_, err := os.Stat(n.file("stopped.json"))
	return !errors.Is(err, os.ErrNotExist)
}

// Leave deletes this computer's key and shares. A running process notices the
// missing key and disconnects. A computer connected by account also tells the
// network, which frees its place; without an answer it leaves all the same.
func (n *Node) Leave() error {
	var failures []error
	member, err := n.membership()
	if err == nil && member.Account != "" {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := ask(ctx, member, askRequest{Do: "leave"}); err != nil {
				n.Log.Warn("the network did not hear that this computer left", "error", err)
			}
		}()
	}
	for _, name := range []string{"identity.json", "shares.json", "status.json", "stopped.json", "shares.lock"} {
		if err := os.Remove(n.file(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

type LocalView struct {
	Joined  bool       `json:"joined"`
	Down    []string   `json:"down,omitempty"` // shares whose service does not answer
	Node    string     `json:"node,omitempty"`
	Account string     `json:"account,omitempty"` // who signed in to connect it
	Shares  []Share    `json:"shares"`
	Status  NodeStatus `json:"status"`
}

func (n *Node) View() (LocalView, error) {
	view := LocalView{Shares: []Share{}, Status: NodeStatus{State: "stopped"}}
	member, err := n.membership()
	if errors.Is(err, ErrNotJoined) {
		return view, nil
	}
	if err != nil {
		return view, err
	}
	view.Joined, view.Node, view.Account = true, member.Node, member.Account
	shares, err := n.readShares()
	if err != nil {
		return view, err
	}
	view.Shares, view.Down = shares.Shares, unanswered(context.Background(), shares.Shares)
	var status NodeStatus
	if readJSON(n.file("status.json"), &status) == nil {
		// A process that died without a final update must not look connected.
		if time.Since(status.UpdatedAt) < 3*n.heartbeat || status.State == "removed" {
			view.Status = status
		} else {
			view.Status.Message = "the connection process is not running"
		}
	}
	return view, nil
}

func (n *Node) writeStatus(status NodeStatus) {
	status.UpdatedAt = time.Now().UTC()
	if err := writePrivate(n.file("status.json"), status); err != nil {
		n.Log.Warn("cannot write status", "error", err)
	}
}

var (
	errStopped    = errors.New("stopped by the owner")
	ErrRemoved    = errors.New("the network operator removed this computer")
	ErrSuperseded = errors.New("another process on this computer took over the connection")
)

// Run keeps the computer connected until ctx ends, the owner stops it, or the
// operator removes it.
func (n *Node) Run(ctx context.Context) error {
	if _, err := n.membership(); err != nil {
		return err
	}
	if err := n.Resume(); err != nil {
		return err
	}
	defer func() {
		// Leave may have run while this process was writing its last status.
		if _, err := n.membership(); errors.Is(err, ErrNotJoined) {
			_ = os.Remove(n.file("status.json"))
		}
	}()
	backoff := time.Second
	line := newLine(n.moving)
	for attempt := 0; ; attempt++ {
		member, err := n.membership()
		if err != nil {
			return nil // the owner left
		}
		endpoints := line.order(append(slices.Clone(member.Endpoints), member.Learned...))
		endpoint := endpoints[attempt%len(endpoints)]
		n.writeStatus(NodeStatus{State: "connecting", Endpoint: endpoint})
		started := time.Now()
		err = n.runSession(ctx, member, endpoint, line)
		if current, gone := n.membership(); gone != nil || !current.PrivateKey.Equal(member.PrivateKey) {
			return nil // the owner left, so what the relay said about it does not matter
		}
		var closed *quic.ApplicationError
		if errors.As(err, &closed) && closed.Remote {
			switch closed.ErrorCode {
			case closeRevoked:
				err = ErrRemoved
			case closeSuperseded:
				return ErrSuperseded // the newer process owns status.json
			}
		}
		switch {
		case errors.Is(err, errStopped) || ctx.Err() != nil:
			n.writeStatus(NodeStatus{State: "stopped"})
			return nil
		case errors.Is(err, ErrRemoved):
			n.writeStatus(NodeStatus{State: "removed", Message: ErrRemoved.Error()})
			return ErrRemoved
		}
		n.Log.Warn("disconnected", "endpoint", endpoint, "error", err, "retryIn", backoff)
		n.writeStatus(NodeStatus{State: "connecting", Endpoint: endpoint, Message: err.Error()})
		if time.Since(started) > time.Minute {
			backoff, attempt = time.Second, len(endpoints)-1 // start over with a direct connection
		}
		if line.ended(closed != nil && closed.Remote) {
			attempt = len(endpoints) - 1 // start over with the fallback
		}
		if attempt%len(endpoints) < len(endpoints)-1 {
			if n.ownerStopped(member) {
				n.writeStatus(NodeStatus{State: "stopped"})
				return nil
			}
			continue // the next address may work at once
		}
		if !n.waitRetry(ctx, member, backoff) {
			n.writeStatus(NodeStatus{State: "stopped"})
			return nil
		}
		backoff = min(backoff*2, 20*time.Second)
	}
}

// ownerStopped also ends a process whose key was deleted or replaced by a new join.
func (n *Node) ownerStopped(running membership) bool {
	current, err := n.membership()
	return err != nil || !current.PrivateKey.Equal(running.PrivateKey) || n.stopped()
}

func (n *Node) waitRetry(ctx context.Context, member membership, delay time.Duration) bool {
	until := time.Now().Add(delay)
	for time.Now().Before(until) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(n.poll, time.Until(until))):
		}
		if n.ownerStopped(member) {
			return false
		}
	}
	return true
}

type activeStreams struct {
	mu    sync.Mutex
	next  int
	items map[int]activeStream
}
type activeStream struct {
	share  Share
	on     *quic.Conn
	cancel context.CancelFunc
}

func (a *activeStreams) add(share Share, on *quic.Conn, cancel context.CancelFunc) (remove func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.next++
	id := a.next
	a.items[id] = activeStream{share, on, cancel}
	return func() { a.mu.Lock(); defer a.mu.Unlock(); delete(a.items, id) }
}
func (a *activeStreams) using(connection *quic.Conn) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, item := range a.items {
		if item.on == connection {
			return true
		}
	}
	return false
}
func (a *activeStreams) keepOnly(shares []Share) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, item := range a.items {
		if !slices.Contains(shares, item.share) {
			item.cancel()
		}
	}
}

func (n *Node) runSession(ctx context.Context, member membership, endpoint string, line *line) error {
	config, leaf, err := sessionTLS(member, sessionALPN)
	if err != nil {
		return err
	}
	connection, hangUp, err := dialRelay(ctx, endpoint, config)
	if err != nil {
		return err
	}
	defer hangUp()
	defer connection.CloseWithError(closeNormal, "")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	active := &activeStreams{items: map[int]activeStream{}}
	go n.serveStreams(ctx, connection, active)
	direct := make(chan *relayConnection)
	if isFallback(endpoint) {
		go n.seekDirect(ctx, member, line, direct)
	}
	renew := time.Until(leaf.NotAfter) < nodeCertificateLifetime*2/3
	var previous []Share
	var lastSync time.Time
	for {
		if n.ownerStopped(member) {
			return errStopped
		}
		current, readErr := n.readShares()
		if readErr != nil {
			return errStopped
		}
		active.keepOnly(current.Shares)
		if lastSync.IsZero() || !slices.Equal(previous, current.Shares) || time.Since(lastSync) >= n.heartbeat {
			response, syncErr := syncOnce(ctx, connection, syncRequest{Shares: current.Shares, Platform: runtime.GOOS + "/" + runtime.GOARCH, Version: Version, Renew: renew, Down: unanswered(ctx, current.Shares)})
			if syncErr != nil {
				// Prefer the relay's close reason, for example that this computer was removed.
				if cause := context.Cause(connection.Context()); cause != nil {
					return cause
				}
				return syncErr
			}
			if response.Error != "" {
				return errors.New(response.Error)
			}
			if len(response.CertificatePEM) > 0 && n.saveRenewal(member, response.CertificatePEM) {
				renew = false
			}
			n.learn(member, response.Endpoints)
			previous, lastSync = current.Shares, time.Now()
			n.writeStatus(NodeStatus{State: "connected", Endpoint: endpoint, Shares: response.Shares, MayPublish: response.MayPublish, MayLook: response.MayLook})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-connection.Context().Done():
			return context.Cause(connection.Context())
		case next := <-direct:
			// The next report goes over the new connection, which makes the relay send
			// new visits there. What the earlier one carries may finish.
			defer next.close()
			go n.serveStreams(ctx, next.Conn, active)
			go n.finish(ctx, &relayConnection{Conn: connection, hangUp: hangUp}, active)
			connection, endpoint, lastSync = next.Conn, next.endpoint, time.Time{}
			line.moved()
			n.Log.Info("moved from the fallback to a direct connection", "endpoint", endpoint)
		case <-time.After(n.poll):
		}
	}
}

// sessionTLS identifies this computer to its relay.
func sessionTLS(member membership, protocol string) (*tls.Config, *x509.Certificate, error) {
	leaf, err := parseCertificatePEM(member.CertificatePEM)
	if err != nil {
		return nil, nil, err
	}
	config, err := clientTLS(member.Authority, protocol)
	if err != nil {
		return nil, nil, err
	}
	config.Certificates = []tls.Certificate{{Certificate: [][]byte{leaf.Raw}, PrivateKey: member.PrivateKey}}
	return config, leaf, nil
}

func (n *Node) serveStreams(ctx context.Context, connection *quic.Conn, active *activeStreams) {
	for {
		stream, err := connection.AcceptStream(ctx)
		if err != nil {
			return
		}
		go n.serveStream(ctx, connection, stream, active)
	}
}

func (n *Node) saveRenewal(member membership, renewed []byte) bool {
	leaf, err := parseCertificatePEM(renewed)
	if err != nil || !member.PrivateKey.Public().(ed25519.PublicKey).Equal(leaf.PublicKey) {
		return false
	}
	return n.editMembership(member, func(current *membership) { current.CertificatePEM = renewed })
}

func (n *Node) editMembership(running membership, edit func(*membership)) bool {
	// Do not write the identity back if the owner left in the meantime.
	current, err := n.membership()
	if err != nil || !current.PrivateKey.Equal(running.PrivateKey) {
		return false
	}
	edit(&current)
	return writePrivate(n.file("identity.json"), current) == nil
}

// learn keeps addresses that the relay got after this computer was invited. The
// invited ones stay in use, so a wrong new address cannot cut the computer off.
func (n *Node) learn(running membership, endpoints []string) {
	if len(endpoints) == 0 || len(endpoints) > 16 || slices.ContainsFunc(endpoints, func(e string) bool { return checkEndpoint(e) != nil }) {
		return
	}
	if current, err := n.membership(); err == nil && !slices.Equal(current.Learned, endpoints) {
		n.editMembership(running, func(current *membership) { current.Learned = endpoints })
	}
}

// unanswered names the shares that nothing answers on, so visitors and the
// operator hear that a program is not running instead of guessing.
func unanswered(ctx context.Context, shares []Share) []string {
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	failed := make([]bool, len(shares))
	var wait sync.WaitGroup
	for i, share := range shares {
		wait.Add(1)
		go func() {
			defer wait.Done()
			connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", share.Target)
			if failed[i] = err != nil; err == nil {
				connection.Close()
			}
		}()
	}
	wait.Wait()
	var names []string
	for i, share := range shares {
		if failed[i] {
			names = append(names, share.Name)
		}
	}
	return names
}

func syncOnce(ctx context.Context, connection *quic.Conn, request syncRequest) (syncResponse, error) {
	var response syncResponse
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stream, err := connection.OpenStreamSync(ctx)
	if err != nil {
		return response, err
	}
	defer stream.CancelRead(0)
	deadline, _ := ctx.Deadline()
	_ = stream.SetDeadline(deadline)
	if err = writeMessage(stream, request); err != nil {
		return response, err
	}
	stream.Close()
	return response, readMessage(stream, &response)
}

// serveStream re-reads the owner's list for every connection and only accepts an
// exact match, so the relay cannot choose what is reached on this computer.
func (n *Node) serveStream(ctx context.Context, connection *quic.Conn, stream *quic.Stream, active *activeStreams) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	refuse := func() {
		_, _ = stream.Write([]byte{streamRefused})
		stream.Close()
		stream.CancelRead(0)
	}
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	request, err := readShareHeader(stream)
	if err != nil {
		refuse()
		return
	}
	defer active.add(request, connection, cancel)()
	current, err := n.readShares()
	target, targetErr := ParseTarget(request.Target, true)
	if err != nil || n.stopped() || targetErr != nil || target != request.Target || !slices.Contains(current.Shares, request) {
		n.Log.Warn("refused a connection to something that is not shared", "share", request.Name)
		refuse()
		return
	}
	local, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	if err != nil {
		n.Log.Warn("the shared service is not running", "share", request.Name, "target", target)
		refuse()
		return
	}
	if _, err = stream.Write([]byte{streamAccepted}); err != nil {
		local.Close()
		return
	}
	_ = stream.SetDeadline(time.Time{})
	pipe(ctx, local, stream)
}

// readShareHeader reads one line without consuming the payload that follows it.
func readShareHeader(r io.Reader) (Share, error) {
	line := make([]byte, 0, 128)
	one := make([]byte, 1)
	for len(line) < 512 {
		if _, err := io.ReadFull(r, one); err != nil {
			return Share{}, err
		}
		if one[0] == '\n' {
			var share Share
			err := json.Unmarshal(line, &share)
			return share, err
		}
		line = append(line, one[0])
	}
	return Share{}, errors.New("share header is too long")
}
