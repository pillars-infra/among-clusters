package edgenode

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	MaxInviteTTL = 7 * 24 * time.Hour
	MaxGrantTTL  = 30 * 24 * time.Hour
	minTTL       = time.Second
)

type RelayConfig struct {
	Directory   string
	TrustDomain string
	Listen      string   // UDP address computers dial
	Endpoints   []string // public host:port values written into invitations
	PublishHost string   // address approved services listen on
	PublishFrom int
	PublishTo   int
	Log         *slog.Logger
	now         func() time.Time
}

type session struct {
	node       string
	public     ed25519.PublicKey
	connection *quic.Conn
	platform   string
	version    string
	shares     map[string]string // name to target, as last reported
}

type publication struct {
	grant    Grant
	listener net.Listener
	cancel   context.CancelFunc
}

type Relay struct {
	config       RelayConfig
	store        *store
	socket       net.PacketConn
	transport    *quic.Transport
	listener     *quic.Listener
	mu           sync.Mutex
	sessions     map[string]*session
	publications map[string]*publication
	enrolling    chan struct{}
	leafMu       sync.Mutex
	leaf         *tls.Certificate
	leafExpires  time.Time
	life         context.Context // parent of every publication; ends with Serve
	stop         context.CancelFunc
}

func NewRelay(config RelayConfig) (*Relay, error) {
	if config.now == nil {
		config.now = time.Now
	}
	if config.Log == nil {
		config.Log = slog.New(slog.DiscardHandler)
	}
	if config.TrustDomain == "" || strings.ContainsAny(config.TrustDomain, "/: ") {
		return nil, errors.New("trust domain must be a plain name such as network.example")
	}
	if len(config.Endpoints) == 0 {
		return nil, errors.New("at least one public endpoint is required")
	}
	for _, endpoint := range config.Endpoints {
		if _, _, err := net.SplitHostPort(endpoint); err != nil {
			return nil, fmt.Errorf("public endpoint: %w", err)
		}
	}
	if config.PublishFrom < 1 || config.PublishTo > 65535 || config.PublishFrom > config.PublishTo {
		return nil, errors.New("publish port range is invalid")
	}
	state, err := openStore(config.Directory, config.TrustDomain, config.now)
	if err != nil {
		return nil, err
	}
	r := &Relay{config: config, store: state, sessions: map[string]*session{}, publications: map[string]*publication{}, enrolling: make(chan struct{}, 32)}
	r.life, r.stop = context.WithCancel(context.Background())
	if _, err = r.certificate(nil); err != nil {
		return nil, err
	}
	if r.socket, err = net.ListenPacket("udp", config.Listen); err != nil {
		return nil, err
	}
	r.transport = &quic.Transport{Conn: r.socket}
	r.listener, err = r.transport.Listen(r.tlsConfig(), &quic.Config{
		KeepAlivePeriod: 15 * time.Second, HandshakeIdleTimeout: 5 * time.Second,
		MaxIncomingStreams: 8, MaxIncomingUniStreams: -1})
	if err != nil {
		r.socket.Close()
		return nil, err
	}
	return r, nil
}

func (r *Relay) Addr() net.Addr { return r.listener.Addr() }

func (r *Relay) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.leafMu.Lock()
	defer r.leafMu.Unlock()
	now := r.config.now()
	if r.leaf != nil && now.Before(r.leafExpires.Add(-relayCertificateLifetime/2)) {
		return r.leaf, nil
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	der, err := issue(r.store.authority, r.store.state.AuthorityKey, spiffe(r.config.TrustDomain, relayPath), public,
		x509.ExtKeyUsageServerAuth, relayCertificateLifetime, now)
	if err != nil {
		return nil, err
	}
	r.leaf = &tls.Certificate{Certificate: [][]byte{der, r.store.state.AuthorityDER}, PrivateKey: private}
	r.leafExpires = now.Add(relayCertificateLifetime)
	return r.leaf, nil
}

// tlsConfig lets a caller without a certificate reach enrollment only.
func (r *Relay) tlsConfig() *tls.Config {
	roots := x509.NewCertPool()
	roots.AddCert(r.store.authority)
	enroll := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{enrollALPN}, GetCertificate: r.certificate}
	member := enroll.Clone()
	member.NextProtos = []string{sessionALPN}
	member.ClientAuth = tls.RequireAndVerifyClientCert
	member.ClientCAs = roots
	member.Time = r.config.now
	return &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{sessionALPN, enrollALPN},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == enrollALPN {
				return enroll, nil
			}
			return member, nil
		}}
}

func (r *Relay) Serve(ctx context.Context) error {
	defer r.shutdown()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			r.reconcile()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	for {
		connection, err := r.listener.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if connection.ConnectionState().TLS.NegotiatedProtocol == enrollALPN {
			go r.serveEnrollment(ctx, connection)
		} else {
			go r.serveSession(ctx, connection)
		}
	}
}

func (r *Relay) shutdown() {
	r.stop()
	r.listener.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, item := range r.publications {
		item.cancel()
		delete(r.publications, key)
	}
	for _, item := range r.sessions {
		item.connection.CloseWithError(closeNormal, "relay stopping")
	}
	r.transport.Close()
	r.socket.Close() // free the port even if a handshake was still in progress
}

func (r *Relay) serveEnrollment(ctx context.Context, connection *quic.Conn) {
	select {
	case r.enrolling <- struct{}{}:
		defer func() { <-r.enrolling }()
	default:
		connection.CloseWithError(closeNormal, "busy")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	defer connection.CloseWithError(closeNormal, "")
	stream, err := connection.AcceptStream(ctx)
	if err != nil {
		return
	}
	deadline, _ := ctx.Deadline()
	_ = stream.SetDeadline(deadline)
	var request enrollRequest
	if readMessage(stream, &request) != nil {
		return
	}
	node, der, err := r.store.enroll(request.Token, request.PublicKey)
	response := enrollResponse{}
	if err != nil {
		response.Error = errInvite.Error()
		if !errors.Is(err, errInvite) {
			response.Error = "the relay could not save the registration; try again"
		}
		r.config.Log.Warn("enrollment refused", "remote", connection.RemoteAddr().String(), "error", err)
	} else {
		response.CertificatePEM = certificatePEM(der)
		r.config.Log.Info("node enrolled", "node", node, "remote", connection.RemoteAddr().String())
	}
	_ = writeMessage(stream, response)
	stream.Close()
	// The computer closes after reading; closing first could drop the reply.
	select {
	case <-connection.Context().Done():
	case <-ctx.Done():
	}
}

func (r *Relay) serveSession(ctx context.Context, connection *quic.Conn) {
	certificates := connection.ConnectionState().TLS.PeerCertificates
	if len(certificates) == 0 || len(certificates[0].URIs) != 1 {
		connection.CloseWithError(closeRevoked, "identity required")
		return
	}
	id := certificates[0].URIs[0]
	node, isNode := strings.CutPrefix(id.Path, nodePath)
	public, isKey := certificates[0].PublicKey.(ed25519.PublicKey)
	if !isNode || !isKey || id.Host != r.config.TrustDomain {
		connection.CloseWithError(closeRevoked, "identity required")
		return
	}
	current := &session{node: node, public: public, connection: connection, shares: map[string]string{}}
	r.mu.Lock()
	// Checked under the same lock as Revoke, so a revoked node cannot slip in.
	if !r.store.authorized(node, public) {
		r.mu.Unlock()
		connection.CloseWithError(closeRevoked, "this computer was removed from the network")
		r.config.Log.Warn("session refused", "node", node, "remote", connection.RemoteAddr().String())
		return
	}
	previous := r.sessions[node]
	r.sessions[node] = current
	r.mu.Unlock()
	if previous != nil {
		previous.connection.CloseWithError(closeSuperseded, "another connection for this computer replaced this one")
	}
	r.config.Log.Info("node connected", "node", node, "remote", connection.RemoteAddr().String())
	defer func() {
		// Closed before it is forgotten, so shutdown always tells the computer.
		connection.CloseWithError(closeNormal, "relay stopping")
		r.mu.Lock()
		if r.sessions[node] == current {
			delete(r.sessions, node)
		}
		r.mu.Unlock()
		r.config.Log.Info("node disconnected", "node", node)
	}()
	for {
		stream, err := connection.AcceptStream(ctx)
		if err != nil {
			return
		}
		go r.serveSync(current, stream)
	}
}

func (r *Relay) serveSync(current *session, stream *quic.Stream) {
	defer stream.Close()
	defer stream.CancelRead(0)
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	var request syncRequest
	if readMessage(stream, &request) != nil {
		return
	}
	shares := map[string]string{}
	invalid := len(request.Shares) > maxShares
	for _, share := range request.Shares {
		target, err := ParseTarget(share.Target, true)
		if err != nil || target != share.Target || ValidName(share.Name) != nil {
			invalid = true
			break
		}
		shares[share.Name] = target
	}
	if invalid {
		_ = writeMessage(stream, syncResponse{Error: "the relay refused an invalid share"})
		return
	}
	r.mu.Lock()
	current.shares, current.platform, current.version = shares, clip(request.Platform), clip(request.Version)
	r.closeMismatchedLocked()
	r.mu.Unlock()
	response := syncResponse{Shares: []ShareStatus{}}
	for name, target := range shares {
		status := ShareStatus{Name: name, State: "pending"}
		if grant, ok := r.store.grant(current.node, name); ok && grant.Target == target {
			status.State, status.ExpiresAt = "approved", &grant.ExpiresAt
		}
		response.Shares = append(response.Shares, status)
	}
	sort.Slice(response.Shares, func(i, j int) bool { return response.Shares[i].Name < response.Shares[j].Name })
	if request.Renew {
		if der, err := r.store.renew(current.node, current.public); err == nil {
			response.CertificatePEM = certificatePEM(der)
		}
	}
	_ = writeMessage(stream, response)
}

// clip keeps computer-supplied text short and printable before an operator, or
// an AI assistant acting for one, reads it.
func clip(value string) string {
	clean := strings.Map(func(c rune) rune {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("./_+-", c) {
			return c
		}
		return -1
	}, value)
	return clean[:min(len(clean), 40)]
}

// closeMismatchedLocked stops traffic when a computer withdraws a share or moves
// it to a target the operator never saw. The approval itself is kept.
func (r *Relay) closeMismatchedLocked() {
	for key, item := range r.publications {
		current := r.sessions[item.grant.Node]
		if current != nil && current.shares[item.grant.Share] != item.grant.Target {
			item.cancel()
			delete(r.publications, key)
		}
	}
}

// reconcile makes the open listeners equal the approvals that are usable now.
func (r *Relay) reconcile() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.life.Err() != nil {
		return
	}
	active := r.store.activeGrants()
	for key, item := range r.publications {
		if grant, ok := active[key]; !ok || grant != item.grant {
			item.cancel()
			delete(r.publications, key)
		}
	}
	for key, grant := range active {
		current := r.sessions[grant.Node]
		if r.publications[key] != nil || current == nil || current.shares[grant.Share] != grant.Target {
			continue
		}
		if err := r.publishLocked(key, grant); err != nil {
			r.config.Log.Error("cannot publish share", "share", key, "port", grant.Port, "error", err)
		}
	}
}

func (r *Relay) publishLocked(key string, grant Grant) error {
	listener, err := net.Listen("tcp", net.JoinHostPort(r.config.PublishHost, strconv.Itoa(grant.Port)))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(r.life)
	context.AfterFunc(ctx, func() { listener.Close() })
	r.publications[key] = &publication{grant: grant, listener: listener, cancel: cancel}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				time.Sleep(50 * time.Millisecond) // for example, out of file descriptors
				continue
			}
			go r.forward(ctx, client, grant)
		}
	}()
	return nil
}

func (r *Relay) forward(ctx context.Context, client net.Conn, grant Grant) {
	defer client.Close()
	key := grantKey(grant.Node, grant.Share)
	r.mu.Lock()
	current := r.sessions[grant.Node]
	usable := current != nil && current.shares[grant.Share] == grant.Target
	r.mu.Unlock()
	if active, ok := r.store.grant(grant.Node, grant.Share); !usable || !ok || active != grant {
		return
	}
	openContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	stream, err := current.connection.OpenStreamSync(openContext)
	cancel()
	if err != nil {
		r.config.Log.Warn("share unreachable", "share", key, "error", err)
		return
	}
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	status := []byte{streamRefused}
	if err = writeMessage(stream, Share{Name: grant.Share, Target: grant.Target}); err == nil {
		_, err = io.ReadFull(stream, status)
	}
	if err != nil || status[0] != streamAccepted {
		stream.CancelRead(0)
		stream.CancelWrite(0)
		r.config.Log.Warn("share refused by computer", "share", key, "error", err)
		return
	}
	_ = stream.SetDeadline(time.Time{})
	started := time.Now()
	sent, received := pipe(ctx, client, stream)
	r.config.Log.Info("connection closed", "share", key, "client", client.RemoteAddr().String(),
		"bytesToNode", sent, "bytesFromNode", received, "seconds", int(time.Since(started).Seconds()))
}

func checkTTL(ttl, limit time.Duration) error {
	if ttl < minTTL || ttl > limit {
		return fmt.Errorf("duration must be between %s and %s", minTTL, limit)
	}
	return nil
}

type InviteResult struct {
	Node      string    `json:"node"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (r *Relay) Invite(node string, ttl time.Duration) (InviteResult, error) {
	if err := errors.Join(ValidName(node), checkTTL(ttl, MaxInviteTTL)); err != nil {
		return InviteResult{}, err
	}
	token, expires, err := r.store.invite(node, ttl)
	if err != nil {
		return InviteResult{}, err
	}
	code, err := Invite{Node: node, Endpoints: r.config.Endpoints, CASHA256: fingerprint(r.store.state.AuthorityDER), Token: token, ExpiresAt: expires}.Encode()
	r.config.Log.Info("invitation created", "node", node, "expiresAt", expires)
	return InviteResult{Node: node, Code: code, ExpiresAt: expires}, err
}

// Approve accepts exactly the target the computer reports now. expectTarget is
// what the operator reviewed, so a change between review and approval fails.
func (r *Relay) Approve(node, share, expectTarget string, port int, ttl time.Duration) (Grant, error) {
	if err := checkTTL(ttl, MaxGrantTTL); err != nil {
		return Grant{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.sessions[node]
	if current == nil {
		return Grant{}, fmt.Errorf("node %q is offline; approve while it is connected", node)
	}
	target := current.shares[share]
	if target == "" {
		return Grant{}, fmt.Errorf("node %q has not asked to share %q", node, share)
	}
	if target != expectTarget {
		return Grant{}, fmt.Errorf("the reviewed target was %q but the computer now offers %q; review it again", expectTarget, target)
	}
	key := grantKey(node, share)
	active := r.store.activeGrants()
	used := map[int]bool{}
	for other, grant := range active {
		if other != key {
			used[grant.Port] = true
		}
	}
	if port == 0 {
		port = active[key].Port
	}
	for candidate := r.config.PublishFrom; port == 0 && candidate <= r.config.PublishTo; candidate++ {
		if !used[candidate] {
			port = candidate
		}
	}
	if port < r.config.PublishFrom || port > r.config.PublishTo || used[port] {
		return Grant{}, fmt.Errorf("no free port: choose an unused port from %d to %d", r.config.PublishFrom, r.config.PublishTo)
	}
	grant := Grant{Node: node, Share: share, Target: target, Port: port, ExpiresAt: r.config.now().Add(ttl).UTC().Truncate(time.Second)}
	if err := r.store.putGrant(grant); err != nil {
		return Grant{}, err
	}
	if item := r.publications[key]; item != nil {
		item.cancel()
		item.listener.Close()
		delete(r.publications, key)
	}
	if err := r.publishLocked(key, grant); err != nil {
		return Grant{}, errors.Join(fmt.Errorf("port %d cannot be opened: %w", port, err), r.store.deleteGrant(node, share))
	}
	r.config.Log.Info("share approved", "share", key, "target", target, "port", port, "expiresAt", grant.ExpiresAt)
	return grant, nil
}

func (r *Relay) Withdraw(node, share string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.store.deleteGrant(node, share)
	key := grantKey(node, share)
	if item := r.publications[key]; item != nil {
		item.cancel()
		delete(r.publications, key)
	}
	r.config.Log.Info("approval withdrawn", "share", key, "error", err)
	return err
}

func (r *Relay) Revoke(node string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.store.revoke(node)
	for key, item := range r.publications {
		if item.grant.Node == node {
			item.cancel()
			delete(r.publications, key)
		}
	}
	if current := r.sessions[node]; current != nil {
		current.connection.CloseWithError(closeRevoked, "this computer was removed from the network")
		delete(r.sessions, node)
	}
	r.config.Log.Info("node revoked", "node", node, "error", err)
	return err
}

type ShareView struct {
	Name      string     `json:"name"`
	Target    string     `json:"target"`
	Sensitive string     `json:"sensitive,omitempty"`
	State     string     `json:"state"` // pending, approved, changed, offline or withdrawn-by-owner
	Address   string     `json:"address,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}
type NodeView struct {
	Name       string      `json:"name"`
	Online     bool        `json:"online"`
	Platform   string      `json:"platform,omitempty"`
	Version    string      `json:"version,omitempty"`
	EnrolledAt time.Time   `json:"enrolledAt"`
	Shares     []ShareView `json:"shares"`
}

func (r *Relay) Nodes() []NodeView {
	r.mu.Lock()
	defer r.mu.Unlock()
	names, records := r.store.nodes()
	grants := r.store.activeGrants()
	views := []NodeView{}
	for _, name := range names {
		view := NodeView{Name: name, EnrolledAt: records[name].EnrolledAt, Shares: []ShareView{}}
		offered := map[string]string{}
		if current := r.sessions[name]; current != nil {
			view.Online, view.Platform, view.Version, offered = true, current.platform, current.version, current.shares
		}
		for share, target := range offered {
			item := ShareView{Name: share, Target: target, Sensitive: SensitiveService(target), State: "pending"}
			if grant, ok := grants[grantKey(name, share)]; ok {
				item.State = "changed"
				if grant.Target == target {
					item.State, item.ExpiresAt = "approved", &grant.ExpiresAt
					item.Address = net.JoinHostPort(r.config.PublishHost, strconv.Itoa(grant.Port))
				}
			}
			view.Shares = append(view.Shares, item)
		}
		for _, grant := range grants {
			if _, ok := offered[grant.Share]; grant.Node == name && !ok {
				state := "withdrawn-by-owner"
				if !view.Online {
					state = "offline"
				}
				view.Shares = append(view.Shares, ShareView{Name: grant.Share, Target: grant.Target, Sensitive: SensitiveService(grant.Target), State: state, ExpiresAt: &grant.ExpiresAt})
			}
		}
		sort.Slice(view.Shares, func(i, j int) bool { return view.Shares[i].Name < view.Shares[j].Name })
		views = append(views, view)
	}
	return views
}
