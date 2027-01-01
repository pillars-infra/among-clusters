package edgenode

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	NetworkFile string      // the summary a Watcher keeps, for chosen computers; empty is off
	Listen      string      // UDP address computers dial
	Endpoints   []string    // public HOST:PORT values, and https:// addresses of the fallback
	Fallback    string      // TCP address for computers whose network blocks UDP; empty is off
	NotifyURL   string      // chat webhook that hears what operators should act on; a secret
	Login       LoginConfig // lets visitors sign in instead of using a personal link
	LoginBackup LoginConfig // takes over while Login does not answer
	// AccountComputers is how many computers anyone who signs in may connect
	// without an invitation; 0 is off.
	AccountComputers int
	// Sites are pages of websites where those people may see their computers too.
	Sites          []string
	NotifyLanguage string // en (default) or zh
	PublishHost    string // address approved services listen on
	PublishFrom    int
	PublishTo      int
	Console        string // TCP address of the operator's web console; empty is off
	ConsoleURL     string // address operators type, such as http://localhost:8445
	Visitors       string // TCP address of the gate for named visitors; empty is off
	VisitorsURL    string // address visitors get, such as https://*.share.example.com
	Log            *slog.Logger
	now            func() time.Time
}

type session struct {
	node       string
	public     ed25519.PublicKey
	connection *quic.Conn
	platform   string
	version    string
	shares     map[string]string // name to target, as last reported
	down       map[string]bool   // shares whose service did not answer
	reported   bool              // whether the first report has arrived
	since      time.Time
	flow       *flow
	moving     bool // a second connection that has not taken over yet
}

type publication struct {
	grant    Grant
	listener net.Listener           // for AccessNetwork
	proxy    *httputil.ReverseProxy // for AccessPeople
	public   atomic.Int64           // requests by unnamed visitors now
	life     context.Context
	cancel   context.CancelFunc
}

type Relay struct {
	config       RelayConfig
	store        *store
	socket       net.PacketConn
	transport    *quic.Transport
	listener     *quic.Listener
	fallback     *fallback            // nil when off
	notify       *notifier            // nil when off
	reminded     map[string]time.Time // end of the approval each reminder was about
	mu           sync.Mutex
	sessions     map[string]*session
	spare        map[*session]bool // second connections: on trial, or finishing what they carry
	meters       meters
	publications map[string]*publication
	enrolling    chan struct{}
	leafMu       sync.Mutex
	leaf         *tls.Certificate
	leafExpires  time.Time
	life         context.Context // parent of every publication; ends with Serve
	stop         context.CancelFunc

	activity      *activityLog
	visits        *visitBook
	operators     *signins
	owners        *signins // people who look at their own computers
	visitorScheme string
	visitorSuffix string
	login         *loginProvider // nil when off
	backupLogin   *loginProvider // used while login does not answer; nil when off

	connectMu sync.Mutex
	connects  map[string]connectGrant // by hash of the code
	devices   map[string]device       // by code; also under connectMu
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
		if err := checkEndpoint(endpoint); err != nil {
			return nil, fmt.Errorf("public endpoint: %w", err)
		}
	}
	if advertised := slices.ContainsFunc(config.Endpoints, isFallback); advertised != (config.Fallback != "") {
		return nil, errors.New("the fallback needs both an address to listen on and a public endpoint that starts with https://")
	}
	if config.PublishFrom < 1 || config.PublishTo > 65535 || config.PublishFrom > config.PublishTo {
		return nil, errors.New("publish port range is invalid")
	}
	var err error
	var visitorScheme, visitorSuffix string
	if config.Console != "" {
		if config.ConsoleURL, err = parseConsoleURL(config.ConsoleURL); err != nil {
			return nil, err
		}
	} else {
		config.ConsoleURL = ""
	}
	if config.Visitors != "" {
		if visitorScheme, visitorSuffix, err = parseVisitorsURL(config.VisitorsURL); err != nil {
			return nil, err
		}
	}
	state, err := openStore(config.Directory, config.TrustDomain, config.now)
	if err != nil {
		return nil, err
	}
	r := &Relay{config: config, store: state, sessions: map[string]*session{}, spare: map[*session]bool{}, meters: meters{open: map[quic.ConnectionTracingID]*meter{}}, publications: map[string]*publication{}, connects: map[string]connectGrant{}, devices: map[string]device{}, enrolling: make(chan struct{}, 32)}
	if r.activity, err = openActivity(config.Directory); err != nil {
		return nil, err
	}
	if r.reminded = map[string]time.Time{}; config.NotifyURL != "" {
		if r.notify, err = newNotifier(config.NotifyURL, config.NotifyLanguage, config.ConsoleURL, func(err error) {
			config.Log.Warn("cannot send a notification", "error", err)
		}); err != nil {
			return nil, err
		}
	}
	r.visits = openVisitBook(config.Directory)
	r.operators = newSignins("pillars_console", config.now)
	r.visitorScheme, r.visitorSuffix = visitorScheme, visitorSuffix
	r.owners = newSignins(r.mineCookie(), config.now)
	if config.Login != (LoginConfig{}) {
		if r.login, err = newLoginProvider(config.Login, visitorScheme, visitorSuffix, "callback"); err != nil {
			return nil, err
		}
	}
	if err = checkSites(config.Sites); err != nil {
		return nil, err
	}
	if len(config.Sites) > 0 && config.AccountComputers == 0 {
		return nil, errors.New("a website shows people the computers of their account; set --account-computers too")
	}
	if config.AccountComputers < 0 || (config.AccountComputers > 0 && r.login == nil) {
		return nil, errors.New("connecting computers by account needs a login provider; set --login-issuer")
	}
	if config.LoginBackup != (LoginConfig{}) {
		if r.login == nil {
			return nil, errors.New("a backup login provider needs a first one; set --login-issuer")
		}
		if config.LoginBackup.Issuer == config.Login.Issuer {
			return nil, errors.New("the backup login provider must have an issuer of its own")
		}
		if r.backupLogin, err = newLoginProvider(config.LoginBackup, visitorScheme, visitorSuffix, backupCallback); err != nil {
			return nil, fmt.Errorf("backup: %w", err)
		}
	}
	r.life, r.stop = context.WithCancel(context.Background())
	if _, err = r.certificate(nil); err != nil {
		return nil, err
	}
	if r.socket, err = net.ListenPacket("udp", config.Listen); err != nil {
		return nil, err
	}
	r.transport = &quic.Transport{Conn: r.socket}
	quicConfig := &quic.Config{KeepAlivePeriod: 15 * time.Second, HandshakeIdleTimeout: 5 * time.Second,
		MaxIncomingStreams: 8, MaxIncomingUniStreams: -1, Tracer: r.meters.trace}
	if r.listener, err = r.transport.Listen(r.tlsConfig(), quicConfig); err != nil {
		r.socket.Close()
		return nil, err
	}
	if config.Fallback != "" {
		if r.fallback, err = openFallback(config.Fallback, r.tlsConfig(), quicConfig); err != nil {
			r.listener.Close()
			r.socket.Close()
			return nil, fmt.Errorf("fallback: %w", err)
		}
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
	member.NextProtos = []string{sessionALPN, askALPN, moveALPN}
	member.ClientAuth = tls.RequireAndVerifyClientCert
	member.ClientCAs = roots
	member.Time = r.config.now
	return &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{sessionALPN, askALPN, enrollALPN, moveALPN},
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
		for tick := 1; ; tick++ {
			r.reconcile()
			if tick%30 == 0 {
				r.saveVisits()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	if r.notify != nil {
		go r.notify.run(ctx)
	}
	if r.fallback != nil {
		go func() { _ = r.fallback.serve() }()
		go func() { _ = r.accept(ctx, r.fallback.listener) }()
	}
	return r.accept(ctx, r.listener)
}

func (r *Relay) accept(ctx context.Context, listener *quic.Listener) error {
	for {
		connection, err := listener.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			switch connection.ConnectionState().TLS.NegotiatedProtocol {
			case enrollALPN:
				r.serveEnrollment(ctx, connection)
			case askALPN:
				r.serveAsk(ctx, connection)
			case moveALPN:
				r.serveSession(ctx, connection, true)
			default:
				r.serveSession(ctx, connection, false)
			}
			if r.fallback != nil {
				r.fallback.packets.drop(connection.RemoteAddr())
			}
		}()
	}
}

func (r *Relay) saveVisits() {
	if err := r.visits.save(); err != nil {
		r.config.Log.Error("cannot save visit counts", "error", err)
	}
}

func (r *Relay) shutdown() {
	r.stop()
	r.saveVisits()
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
	for item := range r.spare {
		item.connection.CloseWithError(closeNormal, "relay stopping")
	}
	if r.fallback != nil {
		r.fallback.close()
	}
	r.transport.Close()
	r.socket.Close() // free the port even if a handshake was still in progress
}

// oneRequest answers a single question on a connection and lets the computer
// close it. A nil answer is not sent.
func (r *Relay) oneRequest(ctx context.Context, connection *quic.Conn, answer func(*quic.Stream) any) {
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
	response := answer(stream)
	if response == nil {
		return
	}
	_ = writeMessage(stream, response)
	stream.Close()
	// The computer closes after reading; closing first could drop the reply.
	select {
	case <-connection.Context().Done():
	case <-ctx.Done():
	}
}

func (r *Relay) serveEnrollment(ctx context.Context, connection *quic.Conn) {
	r.oneRequest(ctx, connection, func(stream *quic.Stream) any {
		var request enrollRequest
		if readMessage(stream, &request) != nil {
			return nil
		}
		node, der, err := r.store.enroll(request.Token, request.PublicKey)
		if err != nil {
			response := enrollResponse{Error: errInvite.Error()}
			if !errors.Is(err, errInvite) {
				response.Error = "the relay could not save the registration; try again"
			}
			r.config.Log.Warn("enrollment refused", "remote", connection.RemoteAddr().String(), "error", err)
			return response
		}
		r.config.Log.Info("node enrolled", "node", node, "remote", connection.RemoteAddr().String())
		r.record(byComputer, node, "computer-joined", node, "", r.store.account(node))
		return enrollResponse{CertificatePEM: certificatePEM(der)}
	})
}

// identify reads which computer a verified certificate belongs to.
func (r *Relay) identify(connection *quic.Conn) (node string, public ed25519.PublicKey, ok bool) {
	certificates := connection.ConnectionState().TLS.PeerCertificates
	if len(certificates) == 0 || len(certificates[0].URIs) != 1 {
		return "", nil, false
	}
	id := certificates[0].URIs[0]
	node, isNode := strings.CutPrefix(id.Path, nodePath)
	public, isKey := certificates[0].PublicKey.(ed25519.PublicKey)
	return node, public, isNode && isKey && id.Host == r.config.TrustDomain
}

func (r *Relay) serveSession(ctx context.Context, connection *quic.Conn, moving bool) {
	node, public, ok := r.identify(connection)
	if !ok {
		connection.CloseWithError(closeRevoked, "identity required")
		return
	}
	current := &session{node: node, public: public, connection: connection, shares: map[string]string{},
		since: r.config.now().UTC(), flow: &flow{meter: r.meters.of(connection)}, moving: moving}
	r.mu.Lock()
	// Checked under the same lock as Revoke, so a revoked node cannot slip in.
	if !r.store.authorized(node, public) {
		r.mu.Unlock()
		connection.CloseWithError(closeRevoked, "this computer was removed from the network")
		r.config.Log.Warn("session refused", "node", node, "remote", connection.RemoteAddr().String())
		return
	}
	var replaced []*session
	if moving {
		if r.sparesLocked(node) >= maxSpares {
			r.mu.Unlock()
			connection.CloseWithError(closeNormal, "too many connections for this computer")
			return
		}
		r.spare[current] = true
	} else {
		if previous := r.sessions[node]; previous != nil {
			replaced = append(replaced, previous)
		}
		for other := range r.spare {
			if other.node == node {
				replaced = append(replaced, other)
				delete(r.spare, other) // it cannot take over any more
			}
		}
		r.sessions[node] = current
	}
	r.mu.Unlock()
	if r.fallback != nil {
		r.fallback.packets.keep(connection.RemoteAddr())
	}
	for _, previous := range replaced {
		previous.connection.CloseWithError(closeSuperseded, "another connection for this computer replaced this one")
	}
	if !moving {
		r.config.Log.Info("node connected", "node", node, "remote", connection.RemoteAddr().String())
	}
	defer func() {
		// Closed before it is forgotten, so shutdown always tells the computer.
		connection.CloseWithError(closeNormal, "relay stopping")
		r.mu.Lock()
		spare := r.spare[current]
		delete(r.spare, current)
		if r.sessions[node] == current {
			delete(r.sessions, node)
		}
		r.mu.Unlock()
		if !spare {
			r.config.Log.Info("node disconnected", "node", node)
		}
	}()
	for {
		stream, err := connection.AcceptStream(ctx)
		if err != nil {
			return
		}
		go r.serveSync(current, stream)
	}
}

// maxSpares allows one connection on trial while earlier ones finish long visits.
const maxSpares = 4

func (r *Relay) sparesLocked(node string) (count int) {
	for other := range r.spare {
		if other.node == node {
			count++
		}
	}
	return count
}

// takeOverLocked makes a second connection the one that new visits use. The
// computer closes the earlier one when nothing uses it any more.
func (r *Relay) takeOverLocked(current *session) {
	current.moving = false
	delete(r.spare, current)
	if previous := r.sessions[current.node]; previous != nil {
		r.spare[previous] = true
		current.shares, current.down, current.reported = previous.shares, previous.down, previous.reported
		current.since = previous.since
		current.flow.follow(previous.flow)
	}
	r.sessions[current.node] = current
	// A page's proxy keeps connections to use again, which would hold new visits
	// on the earlier connection.
	for _, item := range r.publications {
		if item.grant.Node == current.node && item.proxy != nil {
			go item.proxy.Transport.(*http.Transport).CloseIdleConnections()
			item.proxy = r.newPageProxy(item.life, item.grant)
		}
	}
	r.config.Log.Info("node moved", "node", current.node, "remote", current.connection.RemoteAddr().String())
}

func (r *Relay) serveSync(current *session, stream *quic.Stream) {
	defer stream.Close()
	defer stream.CancelRead(0)
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	var request syncRequest
	if readMessage(stream, &request) != nil {
		return
	}
	if request.Trial {
		_ = writeMessage(stream, syncResponse{Shares: []ShareStatus{}})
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
	down := map[string]bool{}
	for _, name := range request.Down {
		if shares[name] != "" {
			down[name] = true
		}
	}
	r.mu.Lock()
	if current.moving {
		// Revoke closes spare connections under the same lock and forgets them.
		if !r.spare[current] {
			r.mu.Unlock()
			return
		}
		r.takeOverLocked(current)
	}
	previous, reported := current.shares, current.reported
	current.shares, current.down, current.reported = shares, down, true
	current.platform, current.version = clip(request.Platform), clip(request.Version)
	r.closeMismatchedLocked()
	r.mu.Unlock()
	r.recordShareChanges(current.node, previous, shares, reported)
	current.flow.add(FlowEvent{At: r.config.now().UTC(), Kind: "report", Millis: float64(current.flow.roundTrip.Load()) / 1000})
	response := syncResponse{Shares: []ShareStatus{}, Endpoints: r.config.Endpoints, MayPublish: r.store.mayPublish(current.node),
		MayLook: r.config.NetworkFile != "" && r.store.mayLook(current.node)}
	for name, target := range shares {
		status := ShareStatus{Name: name, State: "pending"}
		if grant, ok := r.store.grant(current.node, name); ok && grant.Target == target {
			status.State, status.ExpiresAt, status.Access = "approved", &grant.ExpiresAt, grant.access()
			status.Public = r.publicStatus(grant)
			for _, person := range r.visitorViews(current.node, name) {
				status.People = append(status.People, PersonStatus{Name: person.Name, Watching: person.State == "watching", LastSeen: person.LastSeen})
			}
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

// recordShareChanges notes what the owner started or stopped offering. After a
// reconnect the first report repeats old shares, so only unapproved ones count.
func (r *Relay) recordShareChanges(node string, before, after map[string]string, reported bool) {
	for name, target := range after {
		if before[name] == target {
			continue
		}
		if grant, ok := r.store.grant(node, name); !reported && ((ok && grant.Target == target) || r.lastRequested(node, name) == target) {
			continue
		}
		r.record(byComputer, node, "share-requested", node, name, target)
	}
	for name := range before {
		if after[name] == "" {
			r.record(byComputer, node, "share-stopped", node, name, "")
		}
	}
}

func (r *Relay) lastRequested(node, share string) string {
	for _, event := range r.activity.newest(maxActivityMemory) {
		if event.Node == node && event.Share == share && event.By == byComputer {
			return event.Detail // empty after share-stopped
		}
	}
	return ""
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
	known := r.store.visitorIDs()
	for _, grant := range active {
		if r.config.now().Before(grant.PublicUntil) {
			known[publicVisitor(grant)] = true
		}
	}
	r.visits.keepOnly(known, active)
	if r.notify != nil {
		r.remind(active)
	}
	if r.store.paused() {
		active = nil
	}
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
	if grant.access() == AccessPeople {
		if r.visitorSuffix == "" {
			return errNoGate
		}
		life, cancel := context.WithCancel(r.life)
		r.publications[key] = &publication{grant: grant, proxy: r.newPageProxy(life, grant), life: life, cancel: cancel}
		return nil
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(r.config.PublishHost, strconv.Itoa(grant.Port)))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(r.life)
	context.AfterFunc(ctx, func() { listener.Close() })
	r.publications[key] = &publication{grant: grant, listener: listener, life: ctx, cancel: cancel}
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
	key, started := grantKey(grant.Node, grant.Share), time.Now()
	stream, err := r.openShare(ctx, grant)
	if err != nil {
		r.config.Log.Warn("share unavailable", "share", key, "error", err)
		return
	}
	r.reached(grant, "connection", "", 0, time.Since(started))
	started = time.Now()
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
	token, expires, err := r.store.invite(node, "", ttl)
	if err != nil {
		return InviteResult{}, err
	}
	code, err := Invite{Node: node, Endpoints: r.config.Endpoints, Authority: r.store.state.AuthorityDER, Token: token, ExpiresAt: expires}.Encode()
	r.config.Log.Info("invitation created", "node", node, "expiresAt", expires)
	return InviteResult{Node: node, Code: code, ExpiresAt: expires}, err
}

// Approve accepts exactly the target the computer reports now. expectTarget is
// what the operator reviewed, so a change between review and approval fails.
func (r *Relay) Approve(node, share, expectTarget, access string, port int, ttl time.Duration) (Grant, error) {
	if err := checkTTL(ttl, MaxGrantTTL); err != nil {
		return Grant{}, err
	}
	switch access {
	case "", AccessNetwork:
		access = AccessNetwork
	case AccessPeople:
		if r.visitorSuffix == "" {
			return Grant{}, errNoGate
		}
		if service := SensitiveService(expectTarget); service != "" {
			return Grant{}, fmt.Errorf("%s is not a web page, so it cannot be opened by named visitors", service)
		}
		if port != 0 {
			return Grant{}, errors.New("a page for named visitors has a web address, not a port")
		}
	default:
		return Grant{}, fmt.Errorf("access must be %s or %s", AccessNetwork, AccessPeople)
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
	grant := Grant{Node: node, Share: share, Target: target, Access: access, ExpiresAt: r.config.now().Add(ttl).UTC().Truncate(time.Second)}
	grant.RemindAt = grant.ExpiresAt.Add(-remindLead(ttl))
	previous, renewing := active[key]
	renewing = renewing && previous.access() == access && previous.Target == target
	if access == AccessPeople {
		if grant.Host, grant.PublicUntil = previous.Host, previous.PublicUntil; !renewing {
			grant.Host, grant.PublicUntil = newVisitorHost(share, node), time.Time{}
		}
	} else {
		if port == 0 {
			port = previous.Port
		}
		var err error
		if grant.Port, err = r.choosePort(active, key, port); err != nil {
			return Grant{}, err
		}
	}
	if err := r.store.putGrant(grant); err != nil {
		return Grant{}, err
	}
	if item := r.publications[key]; item != nil {
		item.cancel()
		if item.listener != nil {
			item.listener.Close()
		}
		delete(r.publications, key)
	}
	if !r.store.paused() {
		if err := r.publishLocked(key, grant); err != nil {
			return Grant{}, errors.Join(fmt.Errorf("the share cannot be opened: %w", err), r.store.deleteGrant(node, share))
		}
	}
	r.config.Log.Info("share approved", "share", key, "target", target, "access", access, "port", grant.Port, "expiresAt", grant.ExpiresAt)
	return grant, nil
}

var errNoGate = errors.New("pages for named visitors are off; start the relay with --visitors")

func (g Grant) access() string {
	if g.Access == "" {
		return AccessNetwork
	}
	return g.Access
}

func (r *Relay) choosePort(active map[string]Grant, key string, port int) (int, error) {
	used := map[int]bool{}
	for other, grant := range active {
		if other != key && grant.Port != 0 {
			used[grant.Port] = true
		}
	}
	for candidate := r.config.PublishFrom; port == 0 && candidate <= r.config.PublishTo; candidate++ {
		if !used[candidate] {
			port = candidate
		}
	}
	if port < r.config.PublishFrom || port > r.config.PublishTo || used[port] {
		return 0, fmt.Errorf("no free port: choose an unused port from %d to %d", r.config.PublishFrom, r.config.PublishTo)
	}
	return port, nil
}

// SetPaused closes everything at once without forgetting any approval.
func (r *Relay) SetPaused(paused bool) error {
	err := r.store.setPaused(paused)
	r.reconcile()
	r.config.Log.Info("pause changed", "paused", paused, "error", err)
	return err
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
	for other := range r.spare {
		if other.node == node {
			other.connection.CloseWithError(closeRevoked, "this computer was removed from the network")
			delete(r.spare, other)
		}
	}
	r.config.Log.Info("node revoked", "node", node, "error", err)
	return err
}

type ShareView struct {
	Name      string        `json:"name"`
	Target    string        `json:"target"`
	Sensitive string        `json:"sensitive,omitempty"`
	State     string        `json:"state"` // pending, approved, changed, offline or withdrawn-by-owner
	Address   string        `json:"address,omitempty"`
	ExpiresAt *time.Time    `json:"expiresAt,omitempty"`
	Access    string        `json:"access,omitempty"`
	Down      bool          `json:"down,omitempty"` // the service did not answer on the computer
	Visitors  []VisitorView `json:"visitors,omitempty"`
	Public    *PublicStatus `json:"public,omitempty"` // set while everyone can open it
}
type NodeView struct {
	Name       string      `json:"name"`
	Online     bool        `json:"online"`
	Platform   string      `json:"platform,omitempty"`
	Version    string      `json:"version,omitempty"`
	EnrolledAt time.Time   `json:"enrolledAt"`
	Account    string      `json:"account,omitempty"` // whose sign-in connected it
	MayPublish bool        `json:"mayPublish,omitempty"`
	MayLook    bool        `json:"mayLook,omitempty"`
	Shares     []ShareView `json:"shares"`
}

func (r *Relay) Nodes() []NodeView {
	r.mu.Lock()
	defer r.mu.Unlock()
	names, records := r.store.nodes()
	grants := r.store.activeGrants()
	views := []NodeView{}
	for _, name := range names {
		view := NodeView{Name: name, EnrolledAt: records[name].EnrolledAt, Account: records[name].Account, MayPublish: records[name].MayPublish, MayLook: records[name].MayLook, Shares: []ShareView{}}
		offered, down := map[string]string{}, map[string]bool{}
		if current := r.sessions[name]; current != nil {
			view.Online, view.Platform, view.Version, offered, down = true, current.platform, current.version, current.shares, current.down
		}
		for share, target := range offered {
			item := ShareView{Name: share, Target: target, Sensitive: SensitiveService(target), State: "pending", Down: down[share]}
			if grant, ok := grants[grantKey(name, share)]; ok {
				item.State, item.Access = "changed", grant.access()
				if item.Access == AccessPeople {
					item.Public = r.publicStatus(grant)
					item.Visitors = r.visitorViews(name, share)
				}
				if grant.Target == target {
					item.State, item.ExpiresAt = "approved", &grant.ExpiresAt
					if item.Address = r.visitorAddress(grant); item.Access == AccessNetwork {
						item.Address = net.JoinHostPort(r.config.PublishHost, strconv.Itoa(grant.Port))
					}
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
				view.Shares = append(view.Shares, ShareView{Name: grant.Share, Target: grant.Target, Sensitive: SensitiveService(grant.Target), State: state, ExpiresAt: &grant.ExpiresAt,
					Access: grant.access(), Visitors: r.visitorViews(name, grant.Share)})
			}
		}
		sort.Slice(view.Shares, func(i, j int) bool { return view.Shares[i].Name < view.Shares[j].Name })
		views = append(views, view)
	}
	return views
}
