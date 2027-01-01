package edgenode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

// The gate serves approved web pages to named people. It is separate from the
// console: it can be public, and nothing on it can change an approval.

const (
	gatePrefix    = "/.pillars/"
	visitorHeader = "X-Pillars-Visitor"
)

// parseVisitorsURL accepts an address with one * where the page name goes, such
// as https://*.share.example.com. Every page gets its own name, so browsers keep
// their cookies and storage apart.
func parseVisitorsURL(value string) (scheme, suffix string, err error) {
	parsed, err := url.Parse(value)
	if err != nil {
		return "", "", err
	}
	suffix, ok := strings.CutPrefix(parsed.Host, "*.")
	if !ok || suffix == "" || strings.Contains(suffix, "*") || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.User != nil {
		return "", "", errors.New("the visitor address must look like https://*.share.example.com")
	}
	host := (&url.URL{Host: suffix}).Hostname()
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || host != "localhost") {
		return "", "", errors.New("the visitor address must use https, except for http://*.localhost on this computer")
	}
	return parsed.Scheme, strings.ToLower(suffix), nil
}

func (r *Relay) visitorAddress(grant Grant) string {
	if grant.Host == "" || r.visitorSuffix == "" {
		return ""
	}
	return r.visitorScheme + "://" + grant.Host + "." + r.visitorSuffix
}

// gateCookie uses the __Host- prefix with https, so one shared page cannot set
// the cookie of another.
func (r *Relay) gateCookie() string {
	if r.visitorScheme == "https" {
		return "__Host-pillars_visit"
	}
	return "pillars_visit"
}

func (r *Relay) GateHandler() http.Handler {
	mux := http.NewServeMux()
	assets := assetHandler(gatePrefix+"assets/", "app.css", "common.js", "visitor.js", "device.js", "mine.js")
	mux.Handle("GET "+gatePrefix+"assets/", assets)
	mux.HandleFunc("GET "+gatePrefix+"enter", func(w http.ResponseWriter, _ *http.Request) {
		servePage(w, http.StatusOK, "visitor.html")
	})
	mux.HandleFunc("POST "+gatePrefix+"look", func(w http.ResponseWriter, request *http.Request) { r.serveLink(w, request, false) })
	mux.HandleFunc("POST "+gatePrefix+"open", func(w http.ResponseWriter, request *http.Request) { r.serveLink(w, request, true) })
	mux.HandleFunc("GET "+gatePrefix+"state", r.serveGateState)
	mux.HandleFunc("POST "+gatePrefix+"seen", r.serveNoticeSeen)
	mux.HandleFunc("GET "+gatePrefix+"report", func(w http.ResponseWriter, _ *http.Request) {
		servePageState(w, http.StatusOK, "visitor.html", "report")
	})
	mux.HandleFunc("POST "+gatePrefix+"report", r.serveReport)
	mux.HandleFunc("GET "+gatePrefix+"login", r.serveLoginStart)
	mux.HandleFunc("GET "+gatePrefix+"callback", r.serveLoginCallback)
	mux.HandleFunc("GET "+gatePrefix+backupCallback, r.serveLoginCallback)
	mux.HandleFunc("GET "+gatePrefix+"finish", r.serveLoginFinish)
	mux.HandleFunc("GET "+gatePrefix+"connect", r.serveConnect)
	mux.HandleFunc("POST "+gatePrefix+"connect", r.serveConnectCode)
	for address, page := range map[string]string{gatePrefix + "device": "device.html", minePage: "mine.html"} {
		mux.HandleFunc("GET "+address, func(w http.ResponseWriter, request *http.Request) {
			if !r.accountsOpen(request) {
				explain(w, request, http.StatusNotFound, "closed")
				return
			}
			servePage(w, http.StatusOK, page)
		})
	}
	mux.HandleFunc("GET "+mineApp, r.serveConnect)
	mux.HandleFunc("POST "+mineApp, r.serveAppCode)
	mux.HandleFunc("GET "+mineSite, r.serveConnect)
	mux.HandleFunc("POST "+mineSite, r.serveSiteCode)
	mux.HandleFunc("GET "+minePage+"/about", r.serveAbout)
	mux.HandleFunc("OPTIONS "+minePage+"/{action}", r.serveSitePreflight)
	mux.HandleFunc("POST "+minePage+"/{action}", r.serveMine)
	mux.HandleFunc("POST "+gatePrefix+"device", r.serveDeviceStart)
	mux.HandleFunc("POST "+gatePrefix+"device/poll", r.serveDevicePoll)
	mux.HandleFunc("POST "+gatePrefix+"device/look", r.serveDeviceLook)
	mux.HandleFunc("POST "+gatePrefix+"device/login", r.serveDeviceLogin)
	mux.HandleFunc(gatePrefix, http.NotFound)
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, gatePrefix) {
			mux.ServeHTTP(w, request)
			return
		}
		// The address people type to enter a code is short.
		if request.URL.Path == "/" && request.Method == http.MethodGet && r.accountsOpen(request) {
			gateRedirect(w, gatePrefix+"device")
			return
		}
		r.serveVisit(w, request)
	})
}

func (r *Relay) pageName(request *http.Request) string {
	name, ok := strings.CutSuffix(strings.ToLower(request.Host), "."+r.visitorSuffix)
	if !ok {
		return ""
	}
	return name
}

// serveLink shows what a link is for, or spends it. The secret arrives in the
// body because the part of a link after # is never sent to a server by itself:
// chat previews and scanners that fetch the link cannot use it up.
func (r *Relay) serveLink(w http.ResponseWriter, request *http.Request, spend bool) {
	var input struct{ Secret string }
	if !sameOrigin(request, r.visitorScheme) || !readBody(w, request, &input) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	hash := hashSecret(input.Secret)
	person, grant, ok := r.store.findVisitor(r.pageName(request), func(v visitor) bool { return sameHash(v.LinkHash, hash) })
	if !ok {
		reply(w, http.StatusOK, map[string]any{"state": "closed"})
		return
	}
	view := map[string]any{"state": "invited", "name": person.Name, "node": person.Node, "share": person.Share, "invitedBy": person.InvitedBy, "expiresAt": grant.ExpiresAt}
	if len(person.SessionHash) > 0 {
		view["state"] = "used"
		if cookie, err := request.Cookie(r.gateCookie()); err == nil && sameHash(person.SessionHash, hashSecret(cookie.Value)) {
			view["state"] = "open"
		} else if spend {
			r.record(byVisitor, person.Name, "link-refused", person.Node, person.Share, describeBrowser(request.UserAgent()))
		}
	} else if spend {
		session, err := r.store.openLink(person.ID, hash, describeBrowser(request.UserAgent()))
		switch {
		case errors.Is(err, errLinkUsed):
			view["state"] = "used"
		case err != nil:
			r.config.Log.Error("cannot open visitor link", "error", err)
			replyError(w, http.StatusServiceUnavailable, errors.New("try again"))
			return
		default:
			view["state"] = "open"
			r.setGateCookie(w, r.gateCookie(), session, MaxGrantTTL)
			r.record(byVisitor, person.Name, "link-opened", person.Node, person.Share, describeBrowser(request.UserAgent()))
		}
	}
	reply(w, http.StatusOK, view)
}

func (r *Relay) admitted(request *http.Request) (visitor, Grant, bool) {
	person, grant, _, ok := r.admittedUntil(request)
	return person, grant, ok
}

func (r *Relay) admittedUntil(request *http.Request) (visitor, Grant, time.Time, bool) {
	cookie, err := request.Cookie(r.gateCookie())
	if err != nil {
		return visitor{}, Grant{}, time.Time{}, false
	}
	hash := hashSecret(cookie.Value)
	person, grant, ok := r.store.findVisitor(r.pageName(request), func(v visitor) bool { _, found := v.sessionEnd(hash, Grant{}); return found })
	end, _ := person.sessionEnd(hash, grant)
	return person, grant, end, ok && r.config.now().Before(end)
}

// pageState says why a page can or cannot be opened, in words visitor.js explains.
func (r *Relay) pageState(grant Grant) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.sessions[grant.Node]
	active, ok := r.store.grant(grant.Node, grant.Share)
	switch {
	case !ok || active.Host != grant.Host:
		return "closed"
	case r.store.paused():
		return "paused"
	case current == nil:
		return "offline"
	case current.shares[grant.Share] != grant.Target:
		return "withdrawn"
	case current.down[grant.Share]:
		return "not-running"
	}
	return "ready"
}

func (r *Relay) serveGateState(w http.ResponseWriter, request *http.Request) {
	person, grant, ok := r.admitted(request)
	if !ok {
		if person, grant, ok = r.anyone(request); ok && r.needsNoticeCookie(request) {
			reply(w, http.StatusOK, map[string]any{"state": "notice", "node": grant.Node, "share": grant.Share})
			return
		}
	}
	if !ok {
		reply(w, http.StatusOK, map[string]any{"state": r.outsideState(request), "backup": r.backupLogin != nil})
		return
	}
	reply(w, http.StatusOK, map[string]any{"state": r.pageState(grant), "name": person.Name, "node": grant.Node, "share": grant.Share, "expiresAt": grant.ExpiresAt})
}

// explain answers a page load with a readable page and anything else briefly.
func explain(w http.ResponseWriter, request *http.Request, status int, state string) {
	if request.Method == http.MethodGet && strings.Contains(request.Header.Get("Accept"), "text/html") {
		servePageState(w, status, "visitor.html", state)
		return
	}
	replyError(w, status, errors.New(state))
}

func (r *Relay) serveVisit(w http.ResponseWriter, request *http.Request) {
	person, grant, until, named := r.admittedUntil(request)
	ok := named
	if !named {
		if person, grant, ok = r.anyone(request); ok && r.needsNotice(request) {
			explain(w, request, http.StatusForbidden, "notice")
			return
		}
		until = grant.PublicUntil
	}
	if !ok {
		explain(w, request, http.StatusUnauthorized, r.outsideState(request))
		return
	}
	// Pages of different computers share a parent domain, so the browser sends
	// this cookie with their requests too. Only the page itself may use it.
	if !fromThisPage(request, r.visitorScheme) {
		explain(w, request, http.StatusForbidden, "other-site")
		return
	}
	key := grantKey(grant.Node, grant.Share)
	r.mu.Lock()
	page := r.publications[key]
	var proxy *httputil.ReverseProxy
	if page != nil {
		proxy = page.proxy // replaced when the computer moves to another connection
	}
	r.mu.Unlock()
	if state := r.pageState(grant); page == nil || proxy == nil || page.grant != grant || state != "ready" {
		explain(w, request, http.StatusServiceUnavailable, state)
		return
	}
	if !named {
		if page.public.Add(1) > maxPublicRequests {
			page.public.Add(-1)
			replyError(w, http.StatusTooManyRequests, errors.New("too many people are using this page right now; try again in a moment"))
			return
		}
		defer page.public.Add(-1)
	}
	started := r.config.now()
	ctx, cancel := context.WithTimeout(request.Context(), until.Sub(started))
	defer cancel()
	newVisit, end := r.visits.begin(person.ID, started, cancel)
	counted := &countingWriter{ResponseWriter: w}
	path := request.URL.Path // the proxy may change the request
	defer func() {
		if counted.status == 0 && request.Header.Get("Upgrade") != "" {
			counted.status = http.StatusSwitchingProtocols // written past the counter
		}
		end(key, Request{At: started.UTC(), Visitor: person.Name, Method: clip(request.Method), Path: path[:min(len(path), 200)],
			Status: counted.status, Millis: r.config.now().Sub(started).Milliseconds(), Bytes: counted.bytes})
	}()
	// Looked up again now that a removal can cancel this request.
	again, _, still := r.admitted(request)
	if !named {
		again, _, still = r.anyone(request)
	}
	if !still || again.ID != person.ID {
		explain(counted, request, http.StatusUnauthorized, "closed")
		return
	}
	if newVisit {
		r.record(byVisitor, person.Name, "visit", person.Node, person.Share, person.Browser)
	}
	defer context.AfterFunc(page.life, cancel)()
	proxy.ServeHTTP(counted, request.WithContext(context.WithValue(ctx, visitorKey{}, visiting{person.Name, time.Now()})))
}

type visitorKey struct{}

// visiting is what the proxy knows about the request it forwards.
type visiting struct {
	name    string // empty for an unnamed visitor
	started time.Time
}

type countingWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (c *countingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
func (c *countingWriter) WriteHeader(status int) {
	if c.status == 0 || c.status < 200 {
		c.status = status
	}
	c.ResponseWriter.WriteHeader(status)
}
func (c *countingWriter) Write(data []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	written, err := c.ResponseWriter.Write(data)
	c.bytes += int64(written)
	return written, err
}

func sameOrigin(request *http.Request, scheme string) bool {
	return request.Header.Get("Origin") == scheme+"://"+request.Host
}

func fromThisPage(request *http.Request, scheme string) bool {
	if origin := request.Header.Get("Origin"); origin != "" {
		return strings.EqualFold(origin, scheme+"://"+request.Host)
	}
	site := request.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none" ||
		(request.Header.Get("Sec-Fetch-Mode") == "navigate" && (request.Method == http.MethodGet || request.Method == http.MethodHead))
}

var (
	errOffline = errors.New("the computer is not connected")
	errRefused = errors.New("the computer refused the connection")
)

// openShare asks the computer for one connection to an approved service.
func (r *Relay) openShare(ctx context.Context, grant Grant) (*quic.Stream, error) {
	r.mu.Lock()
	current := r.sessions[grant.Node]
	usable := current != nil && current.shares[grant.Share] == grant.Target
	r.mu.Unlock()
	if active, ok := r.store.grant(grant.Node, grant.Share); !usable || !ok || active != grant || r.store.paused() {
		return nil, errOffline
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stream, err := current.connection.OpenStreamSync(ctx)
	if err != nil {
		return nil, errOffline
	}
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	status := []byte{streamRefused}
	if err = writeMessage(stream, Share{Name: grant.Share, Target: grant.Target}); err == nil {
		_, err = io.ReadFull(stream, status)
	}
	if err != nil || status[0] != streamAccepted {
		stream.CancelRead(0)
		stream.CancelWrite(0)
		r.markDown(current, grant.Share)
		return nil, errors.Join(errRefused, err)
	}
	_ = stream.SetDeadline(time.Time{})
	return stream, nil
}

// markDown remembers a refusal until the computer's next report, so a waiting
// visitor's page does not reload into the same error.
func (r *Relay) markDown(current *session, share string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	down := map[string]bool{share: true}
	for name := range current.down {
		down[name] = true
	}
	current.down = down
}

// streamConn lets the HTTP client use a stream as a connection.
type streamConn struct {
	*quic.Stream
	connection net.Addr
	stop       func() bool
}

func (c *streamConn) LocalAddr() net.Addr  { return c.connection }
func (c *streamConn) RemoteAddr() net.Addr { return c.connection }
func (c *streamConn) Close() error {
	c.stop()
	c.CancelRead(0)
	c.CancelWrite(0)
	return nil
}

// newPageProxy forwards to a web server written for one developer's browser.
// Many of those only answer to their own address, so the request is presented
// exactly as if it had been made on the computer itself.
func (r *Relay) newPageProxy(life context.Context, grant Grant) *httputil.ReverseProxy {
	local := grant.Target
	if host, port, err := net.SplitHostPort(grant.Target); err == nil && net.ParseIP(host).IsLoopback() {
		local = "localhost:" + port
	}
	public, target := r.visitorAddress(grant), "http://"+local
	// Also what a server may call itself in a redirect.
	own := []string{target, "http://" + grant.Target}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			stream, err := r.openShare(ctx, grant)
			if err != nil {
				return nil, err
			}
			connection := &streamConn{Stream: stream, connection: r.listener.Addr()}
			connection.stop = context.AfterFunc(life, func() { stream.CancelRead(0); stream.CancelWrite(0) })
			return connection, nil
		},
		MaxConnsPerHost: 100, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second, DisableCompression: true,
	}
	context.AfterFunc(life, transport.CloseIdleConnections)
	return &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      nil,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", local, local
			for _, name := range []string{"Origin", "Referer"} {
				if rest, ok := strings.CutPrefix(p.Out.Header.Get(name), public); ok && (rest == "" || rest[0] == '/') {
					p.Out.Header.Set(name, target+rest)
				}
			}
			cookies := p.Out.Cookies()
			p.Out.Header.Del("Cookie")
			for _, cookie := range cookies {
				if cookie.Name != r.gateCookie() && cookie.Name != r.noticeCookie() {
					p.Out.AddCookie(cookie)
				}
			}
			for name := range p.Out.Header {
				if strings.HasPrefix(name, "X-Pillars-") {
					p.Out.Header.Del(name)
				}
			}
			visit, _ := p.In.Context().Value(visitorKey{}).(visiting)
			if visit.name != "" { // nobody is named on a public page
				p.Out.Header.Set(visitorHeader, url.PathEscape(visit.name))
			}
		},
		ModifyResponse: func(response *http.Response) error {
			if visit, ok := response.Request.Context().Value(visitorKey{}).(visiting); ok {
				r.reached(grant, "visit", visit.name, response.StatusCode, time.Since(visit.started))
			}
			for _, prefix := range own {
				if rest, ok := strings.CutPrefix(response.Header.Get("Location"), prefix); ok && (rest == "" || rest[0] == '/') {
					response.Header.Set("Location", public+rest)
				}
			}
			cookies := response.Cookies()
			response.Header.Del("Set-Cookie")
			for _, cookie := range cookies {
				if cookie.Name != r.gateCookie() && cookie.Name != r.noticeCookie() {
					cookie.Domain = "" // it belongs to this page's own address
					response.Header.Add("Set-Cookie", cookie.String())
				}
			}
			response.Header.Set("X-Robots-Tag", "noindex")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, request *http.Request, err error) {
			state := r.pageState(grant)
			switch {
			case state != "ready":
			case request.Context().Err() != nil:
				state = "closed" // this person was removed, or left
			case errors.Is(err, errRefused):
				state = "not-running"
			case errors.Is(err, errOffline):
				state = "offline"
			default:
				state = "not-a-page"
			}
			explain(w, request, http.StatusBadGateway, state)
		},
	}
}

// describeBrowser keeps only "Chrome on Mac" from what a browser says of itself.
func describeBrowser(agent string) string {
	find := func(pairs ...string) string {
		for i := 0; i < len(pairs); i += 2 {
			if strings.Contains(agent, pairs[i]) {
				return pairs[i+1]
			}
		}
		return ""
	}
	browser := find("MicroMessenger", "WeChat", "Edg", "Edge", "Firefox", "Firefox", "FxiOS", "Firefox", "CriOS", "Chrome", "Chrome", "Chrome", "Safari", "Safari")
	system := find("iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "Windows", "Windows", "Mac OS", "Mac", "Linux", "Linux")
	if browser == "" || system == "" {
		return fmt.Sprintf("unknown browser %x", sha256.Sum256([]byte(agent)))[:21]
	}
	return browser + " · " + system
}
