package edgenode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func startAccounts(t *testing.T, limit int) (*network, *httptest.Server, *provider) {
	n, gate, idp := startLogin(t)
	n.stop()
	n.config.AccountComputers = limit
	n.start()
	return n, gate, idp
}

// guest is a computer that has not joined and reaches the test's network.
func (n *network) guest(gate *httptest.Server) *Node {
	node := OpenNode(n.t.TempDir())
	node.poll, node.heartbeat, node.devicePoll = 20*time.Millisecond, 200*time.Millisecond, 20*time.Millisecond
	proxy := &http.Transport{DialContext: dialTo(gate.Listener.Addr().String())}
	n.t.Cleanup(proxy.CloseIdleConnections)
	node.web = &http.Client{Transport: proxy, Timeout: 10 * time.Second}
	return node
}

const testNetwork = "http://login.localhost:8447"

// person plays the owner's browser: it goes where the program, the network and
// the provider send it, and returns the last page.
func (n *network) person(gate *httptest.Server, idp *provider, address string) (last string, body string) {
	b := newBrowser(n.t, gate, testNetwork)
	direct := &http.Client{CheckRedirect: b.client.CheckRedirect, Timeout: 10 * time.Second}
	for range 8 {
		client := b.client
		if strings.HasPrefix(address, idp.URL) || strings.HasPrefix(address, "http://127.0.0.1:") {
			client = direct
		}
		response, err := client.Get(address)
		if err != nil {
			n.t.Error(err)
			return "", ""
		}
		raw, _ := io.ReadAll(response.Body)
		response.Body.Close()
		next, err := response.Location()
		if err != nil {
			return address, string(raw)
		}
		address = next.String()
	}
	n.t.Error("too many redirects")
	return "", ""
}

func (n *network) signIn(gate *httptest.Server, idp *provider) (*Node, string, error) {
	node := n.guest(gate)
	page := make(chan string, 1)
	_, _, err := node.SignIn(context.Background(), testNetwork, func(address string) error {
		go func() { _, body := n.person(gate, idp, address); page <- body }()
		return nil
	})
	return node, <-page, err
}

func TestAccountConnectsAComputerAndItsOwnerGivesOutLinks(t *testing.T) {
	n, gate, idp := startAccounts(t, 2)
	idp.as("Li.Lei@Example.com", true)
	node, page, err := n.signIn(gate, idp)
	if err != nil || !strings.Contains(page, "已接入") {
		t.Fatal(err, page)
	}
	view, err := node.View()
	if err != nil || view.Account != "li.lei@example.com" || len(view.Shares) != 0 {
		t.Fatal(view, err)
	}
	result := n.run(node)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "my page") }))
	defer site.Close()
	if _, err = node.Link(context.Background(), "web"); err == nil {
		t.Fatal("linked something that is not shared")
	}
	if _, err = node.Share("web", site.Listener.Addr().String(), false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the share", func() bool { return n.shareState(view.Node, "web") == "pending" })
	first, err := node.Link(context.Background(), "web")
	if err != nil {
		t.Fatal(err)
	}
	second, err := node.Link(context.Background(), "web")
	if err != nil || second.Name == first.Name || second.Link == first.Link || time.Until(first.ExpiresAt) > accountShareTTL {
		t.Fatal(second, err)
	}
	address, secret, _ := strings.Cut(first.Link, "/.pillars/enter#")
	friend, stranger := newBrowser(t, gate, address), newBrowser(t, gate, address)
	if state := friend.state("/.pillars/open", secret); state != "open" {
		t.Fatal(state)
	}
	if status, body, _ := friend.do("GET", "/", ""); status != 200 || body != "my page" {
		t.Fatal(status, body)
	}
	if stranger.state("/.pillars/open", secret) != "used" {
		t.Fatal("one link admitted two browsers")
	}
	if err = node.Unlink(context.Background(), "web"); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := friend.do("GET", "/", ""); status != http.StatusUnauthorized {
		t.Fatal("a link that was taken back still works", status)
	}

	if err = node.Leave(); err != nil {
		t.Fatal(err)
	}
	if err = <-result; err != nil {
		t.Fatal("leaving looked like being removed:", err)
	}
	for _, other := range n.relay.Nodes() {
		if other.Name == view.Node {
			t.Fatal("the network still knows a computer that left")
		}
	}
	if files, _ := os.ReadDir(node.directory); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestOwnersCannotOpenRemoteControlOrMoreThanAFewLinks(t *testing.T) {
	n, gate, idp := startAccounts(t, 1)
	idp.as("a@example.com", true)
	node, _, err := n.signIn(gate, idp)
	if err != nil {
		t.Fatal(err)
	}
	n.run(node)
	view, _ := node.View()
	if _, err = node.Share("ssh", "22", false, true); err != nil {
		t.Fatal(err)
	}
	if _, err = node.Share("web", echoServer(t), false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both shares", func() bool { return n.shareState(view.Node, "ssh") != "" && n.shareState(view.Node, "web") != "" })
	if _, err = node.Link(context.Background(), "ssh"); err == nil {
		t.Fatal("remote control was opened without an operator")
	}
	for range maxAccountPeople {
		if _, err = node.Link(context.Background(), "web"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = node.Link(context.Background(), "web"); err == nil {
		t.Fatal("no limit on links")
	}
	n.clock.advance(accountShareTTL)
	if _, err = node.Link(context.Background(), "web"); err != nil {
		t.Fatal("a new week starts with an empty list:", err)
	}

	// An invited computer still needs its operator.
	invited := n.join("bob")
	invited.editMembership(must(invited.membership()), func(m *membership) { m.Account = "a@example.com" })
	if _, err = invited.Link(context.Background(), "web"); err == nil || err.Error() != errAccountsOnly.Error() {
		t.Fatal(err)
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func TestAccountLimitsAndBlocking(t *testing.T) {
	n, gate, idp := startAccounts(t, 1)
	idp.as("a@example.com", true)
	node, _, err := n.signIn(gate, idp)
	if err != nil {
		t.Fatal(err)
	}
	if _, page, err := n.signIn(gate, idp); err == nil || !strings.Contains(err.Error(), "as many computers") || !strings.Contains(page, "没有接入") {
		t.Fatal(err, page)
	}
	if err = node.Leave(); err != nil {
		t.Fatal(err)
	}
	node, _, err = n.signIn(gate, idp)
	if err != nil {
		t.Fatal("leaving did not free the place:", err)
	}
	result := n.run(node)
	view, _ := node.View()
	eventually(t, "connected", func() bool { v, _ := node.View(); return v.Status.State == "connected" })
	if _, err = n.relay.operate("Neo", "block-account", AdminRequest{Email: "A@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err = <-result; !errors.Is(err, ErrRemoved) {
		t.Fatal(err)
	}
	n.stop()
	n.start() // a block outlasts a restart
	if _, _, err = n.signIn(gate, idp); err == nil || !strings.Contains(err.Error(), "may not connect") {
		t.Fatal(err)
	}
	if _, err = n.relay.operate("Neo", "unblock-account", AdminRequest{Email: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = n.signIn(gate, idp); err != nil {
		t.Fatal(view, err)
	}
}

func TestSignInAnswersOnlyTheProgramThatAsked(t *testing.T) {
	n, gate, idp := startAccounts(t, 3)
	idp.as("a@example.com", false)
	if _, page, err := n.signIn(gate, idp); err == nil || !strings.Contains(err.Error(), "not verified") || !strings.Contains(page, "没有接入") {
		t.Fatal(err, page)
	}
	idp.as("a@example.com", true)

	// Someone who sees the code cannot use it without the verifier.
	verifier := strings.Repeat("v", 43)
	start := func(change ...string) string {
		query := url.Values{"challenge": {"7w_YNF9DSfIdPf_pRjSq646_kPr-2-o9NAl16JGghdM"}, "port": {"61234"}, "state": {strings.Repeat("s", 20)}, "system": {"darwin"}}
		for i := 0; i < len(change); i += 2 {
			query.Set(change[i], change[i+1])
		}
		return "/.pillars/connect?" + query.Encode()
	}
	b := newBrowser(t, gate, testNetwork)
	code := func() string {
		address := testNetwork + start()
		for range 3 {
			client := b.client
			if strings.HasPrefix(address, idp.URL) {
				client = &http.Client{CheckRedirect: b.client.CheckRedirect}
			}
			response, err := client.Get(address)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			address = response.Header.Get("Location")
		}
		back, err := url.Parse(address)
		if err != nil || back.Host != "127.0.0.1:61234" || back.Query().Get("code") == "" {
			t.Fatal(address)
		}
		return back.Query().Get("code")
	}
	redeem := func(code, verifier string, headers ...string) int {
		raw, _ := json.Marshal(map[string]string{"code": code, "verifier": verifier})
		request, _ := http.NewRequest("POST", testNetwork+"/.pillars/connect", strings.NewReader(string(raw)))
		request.Header.Set("Content-Type", "application/json")
		for i := 0; i < len(headers); i += 2 {
			request.Header.Set(headers[i], headers[i+1])
		}
		response, err := b.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	if stolen := code(); redeem(stolen, "guess") == 200 || redeem(stolen, verifier) == 200 {
		t.Fatal("a stolen code worked")
	}
	if redeem(code(), verifier, "Origin", "https://evil.example") == 200 {
		t.Fatal("a web page redeemed a code")
	}
	late := code()
	n.clock.advance(connectLifetime)
	if redeem(late, verifier) == 200 {
		t.Fatal("an old code worked")
	}
	good := code()
	if redeem(good, verifier) != 200 || redeem(good, verifier) == 200 {
		t.Fatal("a code works exactly once")
	}

	for _, bad := range []string{start("port", "80"), start("port", "x"), start("challenge", "short"), start("state", "a b"), "/.pillars/callback?state=connect.x&code=y"} {
		if status, _, header := b.do("GET", bad, ""); status != http.StatusBadRequest || header.Get("Location") != "" {
			t.Fatal(bad, status, header)
		}
	}
	page := newBrowser(t, gate, "http://web-alice-aaaa.localhost:8447")
	if status, _, _ := page.do("GET", start(), ""); status != http.StatusNotFound {
		t.Fatal("a shared page's address starts a connection", status)
	}
	n.stop()
	n.config.AccountComputers = 0
	n.start()
	if status, _, _ := b.do("GET", start(), ""); status != http.StatusNotFound {
		t.Fatal("on without being asked", status)
	}
}

func TestDesktopAppSignsInAndCancels(t *testing.T) {
	n, gate, idp := startAccounts(t, 1)
	idp.as("a@example.com", true)
	t.Setenv("AMONG_NODE_NETWORK", testNetwork)
	node := n.guest(gate)
	ctx, cancel := context.WithCancel(context.Background())
	opened := make(chan string, 1)
	p := &Panel{node: node, life: ctx, open: func(address string) error { opened <- address; return nil }}
	defer p.goodbye()
	defer cancel()
	do := func(action string) PanelState {
		if err := panelActions[action](p, ctx, PanelInput{}); err != nil {
			t.Fatal(err)
		}
		state, err := p.state()
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	if !do("signin").SigningIn {
		t.Fatal("not signing in")
	}
	<-opened
	do("cancel")
	eventually(t, "the cancelled sign-in to end", func() bool { state, _ := p.state(); return !state.SigningIn && state.Failure == "" })
	do("signin")
	<-opened
	do("signin") // the first browser window was closed
	n.person(gate, idp, <-opened)
	eventually(t, "connected", func() bool {
		state, _ := p.state()
		return !state.SigningIn && state.Status.State == "connected" && state.Account == "a@example.com"
	})
}
