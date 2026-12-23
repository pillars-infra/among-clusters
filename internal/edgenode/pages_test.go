package edgenode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// browser is a client with its own cookies that resolves every name to one server.
type browser struct {
	t      *testing.T
	client *http.Client
	origin string
}

func newBrowser(t *testing.T, server *httptest.Server, origin string) *browser {
	jar, _ := cookiejar.New(nil)
	proxy := &http.Transport{DialContext: dialTo(server.Listener.Addr().String())}
	t.Cleanup(proxy.CloseIdleConnections)
	return &browser{t, &http.Client{Jar: jar, Transport: proxy, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, origin}
}

func (b *browser) do(method, path, body string, headers ...string) (int, string, http.Header) {
	b.t.Helper()
	request, err := http.NewRequest(method, b.origin+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if method != http.MethodGet {
		request.Header.Set("Origin", b.origin)
		request.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := b.client.Do(request)
	if err != nil {
		b.t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(raw), response.Header
}

func (b *browser) state(path, secret string) string {
	_, body, _ := b.do("POST", path, `{"secret":"`+secret+`"}`)
	var answer struct{ State string }
	_ = json.Unmarshal([]byte(body), &answer)
	return answer.State
}

func startPages(t *testing.T) (*network, *httptest.Server, *httptest.Server) {
	udp, tcp := freePorts(t)
	n := &network{t: t, clock: &clock{}, directory: t.TempDir()}
	n.config = RelayConfig{Directory: n.directory, TrustDomain: "test.example", Listen: udp, Endpoints: []string{udp},
		PublishHost: "127.0.0.1", PublishFrom: tcp, PublishTo: tcp, now: n.clock.now,
		Console: "unused", ConsoleURL: "http://localhost:8445", Visitors: "unused", VisitorsURL: "http://*.localhost:8447"}
	n.start()
	t.Cleanup(func() { n.stop() })
	// The handlers look the relay up again, so tests can restart it.
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.relay.ConsoleHandler().ServeHTTP(w, r) }))
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.relay.GateHandler().ServeHTTP(w, r) }))
	t.Cleanup(console.Close)
	t.Cleanup(gate.Close)
	return n, console, gate
}

// sharedPage connects a computer whose page is approved for named people.
func (n *network) sharedPage(handler http.Handler) (*Node, string) {
	site := httptest.NewServer(handler)
	n.t.Cleanup(site.Close)
	target := site.Listener.Addr().String()
	node := n.join("alice")
	n.run(node)
	if _, err := node.Share("web", target, false, false); err != nil {
		n.t.Fatal(err)
	}
	eventually(n.t, "share request", func() bool { return n.shareState("alice", "web") == "pending" })
	if _, err := n.relay.Approve("alice", "web", target, AccessPeople, 0, time.Hour); err != nil {
		n.t.Fatal(err)
	}
	return node, target
}

func (n *network) visitor(gate *httptest.Server, name string) (*browser, string, string) {
	n.t.Helper()
	person, err := n.relay.InviteVisitor("Neo", "alice", "web", name, "")
	if err != nil {
		n.t.Fatal(err)
	}
	address, secret, ok := strings.Cut(person.Link, "/.pillars/enter#")
	if !ok {
		n.t.Fatal(person.Link)
	}
	return newBrowser(n.t, gate, address), secret, person.ID
}

func TestVisitorLinkAdmitsOneBrowserAndOnePage(t *testing.T) {
	n, _, gate := startPages(t)
	n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "the page") }))
	first, secret, _ := n.visitor(gate, "Li Lei")
	if status, body, _ := first.do("GET", "/", "", "Accept", "text/html"); status != http.StatusUnauthorized || strings.Contains(body, "the page") {
		t.Fatal(status, body)
	}
	// Looking, as a chat preview might, does not spend the link.
	if state := first.state("/.pillars/look", secret); state != "invited" {
		t.Fatal(state)
	}
	if state := first.state("/.pillars/open", secret); state != "open" {
		t.Fatal(state)
	}
	if status, body, _ := first.do("GET", "/", ""); status != http.StatusOK || body != "the page" {
		t.Fatal(status, body)
	}
	second := newBrowser(t, gate, first.origin)
	if state := second.state("/.pillars/open", secret); state != "used" {
		t.Fatal(state)
	}
	if status, _, _ := second.do("GET", "/", ""); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	// The link of one page is worthless at another address, and guesses fail.
	elsewhere := newBrowser(t, gate, "http://other.localhost:8447")
	if state := elsewhere.state("/.pillars/look", secret); state != "closed" {
		t.Fatal(state)
	}
	if state := second.state("/.pillars/open", "guess"); state != "closed" {
		t.Fatal(state)
	}
	// Another page's script may not use the visitor's cookie.
	for _, headers := range [][]string{{"Origin", "http://other.localhost:8447"}, {"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "no-cors"}} {
		if status, _, _ := first.do("GET", "/", "", headers...); status != http.StatusForbidden {
			t.Fatal(headers, status)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(n.directory, "relay.json")); bytes.Contains(raw, []byte(secret)) {
		t.Fatal("the link was stored in clear")
	}
	if raw, _ := os.ReadFile(filepath.Join(n.directory, "activity.jsonl")); !bytes.Contains(raw, []byte("link-refused")) || bytes.Contains(raw, []byte(secret)) {
		t.Fatal(string(raw))
	}
}

func TestRemovingOnePersonCutsOnlyTheirOpenRequests(t *testing.T) {
	n, _, gate := startPages(t)
	n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "x")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	streams := map[string]io.ReadCloser{}
	ids := map[string]string{}
	for _, name := range []string{"a", "b"} {
		visitor, secret, id := n.visitor(gate, name)
		visitor.client.Timeout = 0
		visitor.state("/.pillars/open", secret)
		response, err := visitor.client.Get(visitor.origin + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if _, err = io.ReadFull(response.Body, make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		streams[name], ids[name] = response.Body, id
	}
	ended := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{})}
	for name, stream := range streams {
		go func() { _, _ = io.Copy(io.Discard, stream); close(ended[name]) }()
	}
	if err := n.relay.RemoveVisitor("Neo", ids["a"]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended["a"]:
	case <-time.After(5 * time.Second):
		t.Fatal("the removed person is still connected")
	}
	select {
	case <-ended["b"]:
		t.Fatal("somebody else was cut too")
	case <-time.After(200 * time.Millisecond):
	}
	if err := n.relay.Withdraw("alice", "web"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended["b"]:
	case <-time.After(5 * time.Second):
		t.Fatal("a withdrawn page is still open")
	}
}

func TestVisitorsSurviveRestartAndRenewalButNotAFreshApproval(t *testing.T) {
	n, _, gate := startPages(t)
	node, target := n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	person, secret, _ := n.visitor(gate, "a")
	person.state("/.pillars/open", secret)
	works := func() bool { status, body, _ := person.do("GET", "/", ""); return status == 200 && body == "ok" }
	if !works() {
		t.Fatal("not admitted")
	}
	n.stop()
	n.start()
	eventually(t, "the page after a relay restart", works)
	if _, err := n.relay.Approve("alice", "web", target, AccessPeople, 0, 2*time.Hour); err != nil || !works() {
		t.Fatal("renewal removed people", err)
	}
	if err := n.relay.SetPaused(true); err != nil || works() {
		t.Fatal("reachable while paused", err)
	}
	if err := n.relay.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "resume", works)
	n.clock.advance(3 * time.Hour)
	if works() {
		t.Fatal("reachable after the approval ended")
	}
	if _, err := n.relay.Approve("alice", "web", target, AccessPeople, 0, time.Hour); err != nil || works() {
		t.Fatal("a new approval let earlier people back in", err)
	}
	if err := node.Unshare("web"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "owner stop", func() bool { return n.shareState("alice", "web") == "withdrawn-by-owner" })
}

func TestLocalServerSeesALocalRequest(t *testing.T) {
	n, _, gate := startPages(t)
	seen := make(chan *http.Request, 1)
	_, target := n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		w.Header().Set("Location", "http://"+r.Host+"/next")
		w.Header().Add("Set-Cookie", "app=1; Domain=localhost")
		w.Header().Add("Set-Cookie", "pillars_visit=stolen")
		w.WriteHeader(http.StatusFound)
	}))
	person, secret, _ := n.visitor(gate, "李雷")
	person.state("/.pillars/open", secret)
	status, _, header := person.do("POST", "/form", "", "X-Pillars-Visitor", "admin", "X-Pillars-Other", "1")
	request := <-seen
	_, port, _ := strings.Cut(target, ":")
	if request.Host != "localhost:"+port || request.Header.Get("Origin") != "http://localhost:"+port {
		t.Fatal(request.Host, request.Header)
	}
	if request.Header.Get("Cookie") != "" || request.Header.Get(visitorHeader) != "%E6%9D%8E%E9%9B%B7" || request.Header.Get("X-Pillars-Other") != "" {
		t.Fatal(request.Header)
	}
	if status != http.StatusFound || header.Get("Location") != person.origin+"/next" {
		t.Fatal(status, header)
	}
	if cookies := header.Values("Set-Cookie"); len(cookies) != 1 || cookies[0] != "app=1" {
		t.Fatal(cookies)
	}
}

func TestConsoleNeedsASingleUseSignin(t *testing.T) {
	n, console, gate := startPages(t)
	operator := newBrowser(t, console, "http://localhost:8445")
	if status, _, _ := operator.do("POST", "/api/state", "{}"); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	result, err := n.relay.Signin("Neo")
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := strings.Cut(result["link"].(string), "#")
	signin := `{"secret":"` + secret + `"}`
	if status, body, _ := operator.do("POST", "/api/signin", signin); status != 200 {
		t.Fatal(status, body)
	}
	if status, _, _ := newBrowser(t, console, operator.origin).do("POST", "/api/signin", signin); status != http.StatusUnauthorized {
		t.Fatal("a sign-in link worked twice", status)
	}
	if status, body, _ := operator.do("POST", "/api/state", "{}"); status != 200 || !strings.Contains(body, `"operator":"Neo"`) {
		t.Fatal(status, body)
	}
	for _, origin := range []string{"", "http://web-alice.localhost:8447", "http://localhost:3000"} {
		if status, _, _ := operator.do("POST", "/api/pause", "{}", "Origin", origin); status != http.StatusForbidden {
			t.Fatal("another page could act for the operator", origin, status)
		}
	}
	if status, _, _ := newBrowser(t, console, "http://rebound.example:8445").do("GET", "/", ""); status != http.StatusForbidden {
		t.Fatal("answered to a foreign name", status)
	}
	// Actions a console may not offer, and a console session at the gate.
	for _, action := range []string{"signin-link", "nodes", "unknown"} {
		if status, _, _ := operator.do("POST", "/api/"+action, "{}"); status != http.StatusNotFound {
			t.Fatal(action, status)
		}
	}
	if status, _, _ := newBrowser(t, gate, "http://localhost:8445").do("GET", "/", ""); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	if status, _, header := operator.do("POST", "/api/signout", "{}"); status != 200 || !strings.Contains(header.Get("Set-Cookie"), "HttpOnly") {
		t.Fatal(status, header)
	}
	if status, _, _ := operator.do("POST", "/api/state", "{}"); status != http.StatusUnauthorized {
		t.Fatal("still signed in after signing out", status)
	}
	result, _ = n.relay.Signin("Neo")
	_, secret, _ = strings.Cut(result["link"].(string), "#")
	operator.do("POST", "/api/signin", `{"secret":"`+secret+`"}`)
	if status, _, _ := operator.do("POST", "/api/state", "{}"); status != 200 {
		t.Fatal(status)
	}
	n.clock.advance(signinSessionLifetime + time.Minute)
	if status, _, _ := operator.do("POST", "/api/state", "{}"); status != http.StatusUnauthorized {
		t.Fatal("the session did not end", status)
	}
}

func TestOwnerPanelIsPrivateAndEditsTheSameShares(t *testing.T) {
	n, _, _ := startPages(t)
	ctx, cancel := context.WithCancel(context.Background())
	node := OpenNode(t.TempDir())
	node.poll, node.heartbeat = 20*time.Millisecond, 200*time.Millisecond
	panel, err := NewPanel(ctx, node)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- panel.Serve() }()
	server := &httptest.Server{Listener: panel.listen}
	origin, secret, _ := strings.Cut(panel.Link(), "/#")
	owner := newBrowser(t, server, origin)
	if status, _, _ := owner.do("POST", "/api/join", `{"code":"x"}`); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	owner.do("POST", "/api/signin", `{"secret":"`+secret+`"}`)
	if status, body, _ := owner.do("POST", "/api/join", `{"code":"`+n.invite("alice")+`"}`); status != 200 {
		t.Fatal(status, body)
	}
	target := echoServer(t)
	if status, body, _ := owner.do("POST", "/api/share", `{"name":"web","target":"`+target+`"}`); status != 200 {
		t.Fatal(status, body)
	}
	eventually(t, "the request to arrive", func() bool { return n.shareState("alice", "web") == "pending" })
	if status, body, _ := owner.do("POST", "/api/share", `{"name":"ssh","target":"22"}`); status != http.StatusUnprocessableEntity || !strings.Contains(body, "SSH") {
		t.Fatal(status, body)
	}
	// Connect clicked while the stop is still taking effect must not be lost.
	owner.do("POST", "/api/stop", "{}")
	owner.do("POST", "/api/start", "{}")
	eventually(t, "reconnect at once", func() bool { return n.relay.Nodes()[0].Online && !node.stopped() })
	time.Sleep(300 * time.Millisecond)
	if !n.relay.Nodes()[0].Online {
		t.Fatal("the later request to connect was ignored")
	}
	if status, _, _ := owner.do("POST", "/api/stop", "{}"); status != 200 {
		t.Fatal(status)
	}
	eventually(t, "disconnect", func() bool { return !n.relay.Nodes()[0].Online })
	if status, _, _ := owner.do("POST", "/api/start", "{}"); status != 200 {
		t.Fatal(status)
	}
	eventually(t, "reconnect", func() bool { return n.relay.Nodes()[0].Online })
	// Leaving and joining again right away must end up connected.
	if err := n.relay.Revoke("alice"); err != nil {
		t.Fatal(err)
	}
	owner.do("POST", "/api/leave", "{}")
	if status, body, _ := owner.do("POST", "/api/join", `{"code":"`+n.invite("alice")+`"}`); status != 200 {
		t.Fatal(status, body)
	}
	eventually(t, "the new identity to connect", func() bool { nodes := n.relay.Nodes(); return len(nodes) == 1 && nodes[0].Online })
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestOlderStateAndDefaults(t *testing.T) {
	n := startNetwork(t)
	node := n.join("alice")
	n.run(node)
	address := n.approved(node, "alice", echoServer(t))
	n.stop()
	path := filepath.Join(n.directory, "relay.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]any
	if err = json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	delete(old, "visitors")
	delete(old, "paused")
	delete(old["grants"].(map[string]any)["alice/web"].(map[string]any), "access")
	raw, _ = json.Marshal(old)
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	n.start()
	eventually(t, "a share approved by an older relay", func() bool { return echo(address, []byte("still here")) == nil })
	if _, err = n.relay.Approve("alice", "web", n.relay.Nodes()[0].Shares[0].Target, AccessPeople, 0, time.Hour); err == nil {
		t.Fatal("named visitors were accepted without a gate")
	}
	if _, err = n.relay.Signin("Neo"); err == nil {
		t.Fatal("sign-in without a console")
	}
}

func TestOutsidersCannotFloodTheRecord(t *testing.T) {
	n := startNetwork(t)
	n.relay.record(byOperator, "Neo", "approved", "alice", "web", "")
	for range 3 * maxActivityMemory {
		n.relay.record(byComputer, "alice", "share-requested", "alice", "web", "")
	}
	n.relay.record(byOperator, "Neo", "withdrawn", "alice", "web", "")
	events := n.relay.activity.newest(maxActivityMemory)
	if len(events) != outsideEventsPerHour+2 || events[0].Action != "withdrawn" || events[1].Action != "too-many-events" || events[len(events)-1].Action != "approved" {
		t.Fatal(len(events), events[:2])
	}
	reopened, err := openActivity(n.directory)
	if err != nil || len(reopened.recent) != len(events) {
		t.Fatal(err, len(reopened.recent))
	}
}

func TestPageAddresses(t *testing.T) {
	for value, ok := range map[string]bool{"https://*.share.example": true, "http://*.localhost:1": true, "http://*.share.example": false,
		"https://share.example": false, "https://*.a.*.b": false, "https://*.share.example/x": false, "": false} {
		if _, _, err := parseVisitorsURL(value); (err == nil) != ok {
			t.Error(value, err)
		}
	}
	for value, ok := range map[string]bool{"https://console.example": true, "http://127.0.0.1:1": true, "http://console.example": false, "console": false} {
		if _, err := parseConsoleURL(value); (err == nil) != ok {
			t.Error(value, err)
		}
	}
	if host := newVisitorHost(strings.Repeat("a", 40), strings.Repeat("b", 40)); len(host) > 63 {
		t.Error(host)
	}
}

func dialTo(address string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
}
