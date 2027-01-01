package edgenode

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type mineAnswer struct {
	Error, Address string
	Link           *VisitorLink
	Account        string
	Computers      []MyComputer
}

func (b *browser) mine(action, body string, headers ...string) (int, mineAnswer) {
	b.t.Helper()
	status, raw, _ := b.do("POST", minePage+"/"+action, body, headers...)
	var answer mineAnswer
	_ = json.Unmarshal([]byte(raw), &answer)
	return status, answer
}

func (n *network) ownerBrowser(gate *httptest.Server, idp *provider, email string) *browser {
	n.t.Helper()
	idp.as(email, true)
	b := newBrowser(n.t, gate, testNetwork)
	_, step := b.mine("login", `{}`)
	if last := b.follow(step.Address, idp); last != minePage {
		n.t.Fatal("not signed in: ", last)
	}
	return b
}

func TestOwnerSeesAndClosesFromAPhone(t *testing.T) {
	n, gate, idp := startAccounts(t, 2)
	idp.as("li.lei@example.com", true)
	node, _, err := n.signIn(gate, idp)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := node.View()
	n.run(node)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "my page") }))
	defer site.Close()
	if _, err = node.Share("web", site.Listener.Addr().String(), false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the share", func() bool { return n.shareState(view.Node, "web") == "pending" })
	phone := n.ownerBrowser(gate, idp, "li.lei@example.com")
	on := func(more string) string { return `{"node":"` + view.Node + `","share":"web"` + more + `}` }
	web := func() MyShare {
		t.Helper()
		status, state := phone.mine("state", `{}`)
		if status != 200 || state.Account != "li.lei@example.com" || len(state.Computers) != 1 || !state.Computers[0].Online || len(state.Computers[0].Shares) != 1 {
			t.Fatal(status, state)
		}
		return state.Computers[0].Shares[0]
	}
	if share := web(); !share.Offered || share.Open {
		t.Fatal(share)
	}
	visit := func(link string) *browser {
		t.Helper()
		address, secret, _ := strings.Cut(link, "/.pillars/enter#")
		friend := newBrowser(t, gate, address)
		if state := friend.state("/.pillars/open", secret); state != "open" {
			t.Fatal(state)
		}
		if status, body, _ := friend.do("GET", "/", ""); status != 200 || body != "my page" {
			t.Fatal(status, body)
		}
		return friend
	}
	_, one := phone.mine("link", on(""))
	_, two := phone.mine("link", on(""))
	first, second := visit(one.Link.Link), visit(two.Link.Link)
	if share := web(); !share.Open || len(share.People) != 2 || share.People[0].State != "watching" {
		t.Fatal(share)
	}

	// The owner sees these requests arrive at the computer, and nobody else does.
	live := func(b *browser) (status int, computers []LiveComputer, raw string) {
		t.Helper()
		status, raw, _ = b.do("POST", minePage+"/live", `{}`)
		var answer struct{ Computers []LiveComputer }
		_ = json.Unmarshal([]byte(raw), &answer)
		return status, answer.Computers, raw
	}
	status, before, raw := live(phone)
	if status != 200 || len(before) != 1 || !before[0].Online || before[0].Sent == 0 || before[0].Received == 0 || before[0].Millis <= 0 {
		t.Fatal(status, raw)
	}
	visits, reports := 0, 0
	for i, event := range before[0].Events {
		if i > 0 && event.ID != before[0].Events[i-1].ID+1 {
			t.Fatal("events out of order: ", raw)
		}
		switch event.Kind {
		case "visit":
			if visits++; event.Share != "web" || event.Status != 200 || event.Who == "" || event.Millis < 0 { // the clock of Windows is too coarse for a local request
				t.Fatal(event)
			}
		case "report":
			reports++
		}
	}
	if visits != 2 || reports == 0 || strings.Contains(raw, "127.0.0.1") {
		t.Fatal(visits, reports, raw)
	}
	eventually(t, "more packets", func() bool { _, now, _ := live(phone); return now[0].Sent > before[0].Sent })
	if status, theirs, raw := live(n.ownerBrowser(gate, idp, "han.meimei@example.com")); status != 200 || len(theirs) != 0 || strings.Contains(raw, view.Node) {
		t.Fatal("somebody else's computer: ", status, raw)
	}
	if status, _, _ := live(newBrowser(t, gate, testNetwork)); status != 401 {
		t.Fatal(status)
	}

	// Removing one person leaves the other.
	if status, answer := phone.mine("remove-person", on(`,"person":"`+one.Link.ID+`"`)); status != 200 {
		t.Fatal(answer)
	}
	if status, _, _ := first.do("GET", "/", ""); status != 401 {
		t.Fatal(status)
	}
	if status, _, _ := second.do("GET", "/", ""); status != 200 {
		t.Fatal(status)
	}

	// Another account, a signed-out browser and another site change nothing.
	other := n.ownerBrowser(gate, idp, "han.meimei@example.com")
	if _, state := other.mine("state", `{}`); len(state.Computers) != 0 {
		t.Fatal(state)
	}
	stranger := newBrowser(t, gate, testNetwork)
	for _, action := range []string{"link", "close", "private", "remove-person", "remove-computer"} {
		body := on(`,"person":"` + two.Link.ID + `"`)
		if status, answer := other.mine(action, body); status != 422 || answer.Error != errNotYours.Error() || answer.Link != nil {
			t.Fatal(action, status, answer)
		}
		if status, _ := stranger.mine(action, body); status != 401 {
			t.Fatal(action, status)
		}
		for _, origin := range []string{"", "https://evil.example", "http://web-x.localhost:8447"} {
			if status, _ := phone.mine(action, body, "Origin", origin); status != 400 {
				t.Fatal(action, origin, status)
			}
		}
	}
	if status, _ := stranger.mine("state", `{}`); status != 401 {
		t.Fatal(status)
	}
	// Nor can it share something the computer does not offer.
	if status, _ := phone.mine("link", `{"node":"`+view.Node+`","share":"ssh"}`); status != 422 {
		t.Fatal(status)
	}

	if status, answer := phone.mine("close", on("")); status != 200 {
		t.Fatal(answer)
	}
	if status, _, _ := second.do("GET", "/", ""); status != 401 {
		t.Fatal(status)
	}
	if share := web(); share.Open || !share.Offered {
		t.Fatal(share)
	}
	if status, _ := phone.mine("remove-computer", on("")); status != 200 {
		t.Fatal(status)
	}
	if _, state := phone.mine("state", `{}`); len(state.Computers) != 0 {
		t.Fatal("the computer is still there", state)
	}
	if _, err = node.Link(context.Background(), "web"); err == nil {
		t.Fatal("a removed computer still made a link")
	}
	phone.mine("signout", `{}`)
	if status, _ := phone.mine("state", `{}`); status != 401 {
		t.Fatal(status)
	}
}

func TestMyPageNeedsAVerifiedAccount(t *testing.T) {
	n, gate, idp := startAccounts(t, 1)
	idp.as("li.lei@example.com", false)
	b := newBrowser(t, gate, testNetwork)
	_, step := b.mine("login", `{}`)
	b.follow(step.Address, idp)
	if status, _ := b.mine("state", `{}`); status != 401 {
		t.Fatal(status)
	}
	// The answer of the provider works only in the browser that asked for it.
	idp.as("li.lei@example.com", true)
	_, step = b.mine("login", `{}`)
	thief := newBrowser(t, gate, testNetwork)
	thief.follow(step.Address, idp)
	if status, _ := thief.mine("state", `{}`); status != 401 {
		t.Fatal(status)
	}
	_ = n
}

func TestThePhoneAppSignsIn(t *testing.T) {
	n, gate, idp := startAccounts(t, 1)
	verifier, challenge := deviceVerifier()
	state := strings.Repeat("s", 20)
	start := func(who string, verified bool) url.Values {
		t.Helper()
		idp.as(who, verified)

		window := newBrowser(t, gate, testNetwork)
		address := testNetwork + mineApp + "?" + url.Values{"challenge": {challenge}, "state": {state}, "switch": {""}}.Encode()
		for range 6 {
			client := window.client
			if strings.HasPrefix(address, idp.URL) {
				client = &http.Client{CheckRedirect: window.client.CheckRedirect}
			}
			response, err := client.Get(address)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			next, err := response.Location()
			if err != nil {
				t.Fatal("the sign-in stopped at ", address)
			}
			if address = next.String(); strings.HasPrefix(address, appReturn+"?") {
				if next.Query().Get("state") != state {
					t.Fatal(address)
				}
				return next.Query()
			}
		}
		t.Fatal("too many redirects")
		return nil
	}
	swap := func(phone *browser, path, code, verifier string) int {
		t.Helper()
		status, _, _ := phone.do("POST", path, `{"code":"`+code+`","verifier":"`+verifier+`"}`, "Origin", "")
		return status
	}
	phone := newBrowser(t, gate, testNetwork)
	code := start("li.lei@example.com", true).Get("code")
	if status := swap(phone, mineApp, code, verifier); status != 200 {
		t.Fatal(status)
	}
	if status, view := phone.mine("state", `{}`); status != 200 || view.Account != "li.lei@example.com" {
		t.Fatal(status, view)
	}
	thief := newBrowser(t, gate, testNetwork)
	if status := swap(thief, mineApp, code, verifier); status != 403 {
		t.Fatal("a code worked twice", status)
	}
	if status := swap(thief, mineApp, start("li.lei@example.com", true).Get("code"), "guess"); status != 403 {
		t.Fatal("a code worked without its verifier", status)
	}
	// A phone's code does not connect a computer.
	if status := swap(thief, gatePrefix+"connect", start("li.lei@example.com", true).Get("code"), verifier); status != 403 {
		t.Fatal(status)
	}
	if status, _ := thief.mine("state", `{}`); status != 401 {
		t.Fatal(status)
	}
	if answer := start("li.lei@example.com", false); answer.Get("error") != loginUnchecked || answer.Has("code") {
		t.Fatal(answer)
	}
	n.clock.advance(signinSessionLifetime)
	if status, _ := phone.mine("state", `{}`); status != 401 {
		t.Fatal("the sign-in outlived its time", status)
	}
}
