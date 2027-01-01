package edgenode

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testSite, testVerifier = "https://site.example/my/", "the verifier only the page knows"

func startSite(t *testing.T) (*network, *httptest.Server, *provider) {
	n, gate, idp := startAccounts(t, 2)
	n.stop()
	n.config.Sites = []string{testSite, "https://copy.example/"}
	n.start()
	return n, gate, idp
}

// visitSite signs in the way the website's page does and returns what the relay
// put behind the # of its address.
func visitSite(t *testing.T, gate *httptest.Server, idp *provider) url.Values {
	t.Helper()
	challenge := sha256.Sum256([]byte(testVerifier))
	address := testNetwork + mineSite + "?" + url.Values{"site": {testSite}, "state": {"state-state-state"}, "challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}}.Encode()
	b := newBrowser(t, gate, testNetwork)
	for range 8 {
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
		if back, answer, ok := strings.Cut(address, "#"); ok {
			if back != testSite || strings.Contains(back, "?") {
				t.Fatal("returned to ", address)
			}
			values, _ := url.ParseQuery(answer)
			if values.Get("state") != "state-state-state" || values.Get("network") != testNetwork {
				t.Fatal(values)
			}
			return values
		}
	}
	t.Fatal("never returned to the website")
	return nil
}

func swap(b *browser, code, verifier, site, origin string) (int, string, http.Header) {
	status, body, header := b.do("POST", mineSite+"?site="+url.QueryEscape(site), `{"code":"`+code+`","verifier":"`+verifier+`"}`, "Origin", origin)
	var answer struct{ Session string }
	_ = json.Unmarshal([]byte(body), &answer)
	return status, answer.Session, header
}

func TestWebsiteShowsOnlyTheOwnersComputers(t *testing.T) {
	n, gate, idp := startSite(t)
	for _, email := range []string{"li.lei@example.com", "han@example.com"} {
		idp.as(email, true)
		if _, _, err := n.signIn(gate, idp); err != nil {
			t.Fatal(err)
		}
	}
	idp.as("li.lei@example.com", true)
	page := newBrowser(t, gate, testNetwork)
	status, session, header := swap(page, visitSite(t, gate, idp).Get("code"), testVerifier, testSite, "https://site.example")
	if status != 200 || session == "" || header.Get("Access-Control-Allow-Origin") != "https://site.example" || header.Get("Set-Cookie") != "" {
		t.Fatal(status, header)
	}
	as := func(origin, session string) (int, mineAnswer) {
		return page.mine("state", `{}`, "Origin", origin, "Authorization", "Bearer "+session)
	}
	status, mine := as("https://site.example", session)
	if status != 200 || mine.Account != "li.lei@example.com" || len(mine.Computers) != 1 {
		t.Fatal(status, mine)
	}
	var hers string
	for _, node := range n.relay.Nodes() {
		if node.Account == "han@example.com" {
			hers = node.Name
		}
	}
	if status, _ := page.mine("remove-computer", `{"node":"`+hers+`"}`, "Origin", "https://site.example", "Authorization", "Bearer "+session); status != http.StatusUnprocessableEntity {
		t.Fatal("touched somebody else's computer: ", status)
	}

	// The session works for this website only, and not as a cookie.
	if status, _ := as("https://copy.example", session); status != http.StatusUnauthorized {
		t.Fatal("another website used the session: ", status)
	}
	if status, _ := as("https://evil.example", session); status != http.StatusBadRequest {
		t.Fatal("an unknown website was answered: ", status)
	}
	if status, _ := page.mine("state", `{}`, "Cookie", n.relay.mineCookie()+"="+session); status != http.StatusUnauthorized {
		t.Fatal("the session worked as a cookie: ", status)
	}
	// A browser signed in on the relay's own page gives a website nothing.
	phone := n.ownerBrowser(gate, idp, "li.lei@example.com")
	if status, _ := phone.mine("state", `{}`, "Origin", "https://site.example"); status != http.StatusUnauthorized {
		t.Fatal("a website used the cookie: ", status)
	}
	if status, _ := page.mine("signout", `{}`, "Origin", "https://site.example", "Authorization", "Bearer "+session); status != 200 {
		t.Fatal(status)
	}
	if status, _ := as("https://site.example", session); status != http.StatusUnauthorized {
		t.Fatal("still signed in: ", status)
	}
}

func TestWebsiteCodeIsWorthNothingToOthers(t *testing.T) {
	_, gate, idp := startSite(t)
	idp.as("li.lei@example.com", true)
	page := newBrowser(t, gate, testNetwork)
	for name, try := range map[string]func(code string) int{
		"without the verifier": func(code string) int {
			s, _, _ := swap(page, code, "guess", testSite, "https://site.example")
			return s
		},
		"another website": func(code string) int {
			s, _, _ := swap(page, code, testVerifier, "https://copy.example/", "https://copy.example")
			return s
		},
		"an unknown website": func(code string) int {
			s, _, _ := swap(page, code, testVerifier, testSite, "https://evil.example")
			return s
		},
		"the phone app": func(code string) int {
			s, _, _ := page.do("POST", mineApp, `{"code":"`+code+`","verifier":"`+testVerifier+`"}`, "Origin", "")
			return s
		},
		"a computer": func(code string) int {
			s, _, _ := page.do("POST", "/.pillars/connect", `{"code":"`+code+`","verifier":"`+testVerifier+`"}`, "Origin", "")
			return s
		},
		"a second use": func(code string) int {
			if s, _, _ := swap(page, code, testVerifier, testSite, "https://site.example"); s != 200 {
				t.Fatal("first use: ", s)
			}
			s, _, _ := swap(page, code, testVerifier, testSite, "https://site.example")
			return s
		},
	} {
		if status := try(visitSite(t, gate, idp).Get("code")); status != http.StatusForbidden {
			t.Error(name, status)
		}
	}
	// Only an address the operator wrote down gets people sent back to it.
	for _, site := range []string{"", "https://evil.example/", "https://site.example/", testSite + "x", testSite + "?a"} {
		status, _, header := page.do("GET", mineSite+"?"+url.Values{"site": {site}, "state": {"state-state-state"}, "challenge": {strings.Repeat("a", 43)}}.Encode(), "")
		if status != http.StatusForbidden || header.Get("Location") != "" {
			t.Error(site, status)
		}
	}
}

func TestWebsiteAsksBeforeSendingPeople(t *testing.T) {
	n, gate, idp := startSite(t)
	page := newBrowser(t, gate, testNetwork)
	about := func(site string) (answer struct {
		Site                      bool
		Provider, ProviderSignOut string
	}) {
		_, body, header := page.do("GET", minePage+"/about?site="+url.QueryEscape(site), "")
		if header.Get("Access-Control-Allow-Origin") != "*" || json.Unmarshal([]byte(body), &answer) != nil {
			t.Fatal(header, body)
		}
		return answer
	}
	if yes, no := about(testSite), about("https://evil.example/"); !yes.Site || no.Site || yes.Provider != idp.URL || !strings.HasPrefix(yes.ProviderSignOut, idp.URL+"/end?client_id=") || !strings.HasSuffix(yes.ProviderSignOut, "&from=relay") {
		t.Fatal(yes, no)
	}
	for origin, want := range map[string]int{"https://site.example": 204, "https://evil.example": 404} {
		if status, _, header := page.do("OPTIONS", minePage+"/state", "", "Origin", origin); status != want || (header.Get("Access-Control-Allow-Origin") != "") != (want == 204) {
			t.Fatal(origin, status, header)
		}
	}
	// Shared pages have addresses of their own and do not answer any of this.
	if status, _, _ := newBrowser(t, gate, "http://web-abc.localhost:8447").do("GET", minePage+"/about", ""); status != http.StatusNotFound {
		t.Fatal(status)
	}
	for _, site := range []string{"https://site.example", "http://site.example/", "https://*.example/", "https://site.example/#a", "https://a@site.example/", "https://Site.example/"} {
		if checkSites([]string{site}) == nil {
			t.Error("accepted ", site)
		}
	}
	config := n.config
	config.AccountComputers = 0
	if _, err := NewRelay(config); err == nil {
		t.Fatal("a website without accounts")
	}
}

func TestAnAddressThatChangesHandsOpensNothing(t *testing.T) {
	n, gate, idp := startSite(t)
	idp.as("li.lei@example.com", true)
	if _, _, err := n.signIn(gate, idp); err != nil {
		t.Fatal(err)
	}
	idp.subject = "a new colleague"
	if answer := visitSite(t, gate, idp); answer.Get("error") != loginTaken || answer.Has("code") {
		t.Fatal(answer)
	}
	if _, _, err := n.signIn(gate, idp); err == nil || !strings.Contains(err.Error(), "another account") {
		t.Fatal(err)
	}
	// The first person keeps the account under a new address.
	idp.as("lei@example.com", true)
	idp.subject = "person li.lei@example.com"
	phone := newBrowser(t, gate, testNetwork)
	_, step := phone.mine("login", `{}`)
	phone.follow(step.Address, idp)
	if _, mine := phone.mine("state", `{}`); mine.Account != "li.lei@example.com" || len(mine.Computers) != 1 {
		t.Fatal(mine)
	}
	// The operator can hand the address on; the computers are gone by then.
	for _, blocked := range []bool{true, false} {
		if err := n.relay.BlockAccount("li.lei@example.com", blocked); err != nil {
			t.Fatal(err)
		}
	}
	idp.as("li.lei@example.com", true)
	idp.subject = "a new colleague"
	if answer := visitSite(t, gate, idp); !answer.Has("code") {
		t.Fatal(answer)
	}
}

func TestProvidersThatSayLittleOrLie(t *testing.T) {
	_, gate, idp := startSite(t)
	idp.as("li.lei@example.com", true)
	idp.thin = true
	if answer := visitSite(t, gate, idp); !answer.Has("code") {
		t.Fatal("the address is at the userinfo endpoint: ", answer)
	}
	idp.verified = false
	if answer := visitSite(t, gate, idp); answer.Get("error") != loginUnchecked {
		t.Fatal(answer)
	}
	idp.verified, idp.stranger = true, true
	if answer := visitSite(t, gate, idp); answer.Get("error") != loginFailed {
		t.Fatal("userinfo of somebody else: ", answer)
	}
	idp.stranger, idp.issuer = false, "https://other.example"
	if answer := visitSite(t, gate, idp); answer.Get("error") != loginFailed {
		t.Fatal("a token of another issuer: ", answer)
	}
}

func TestAccountsThatOwnNothingAreForgotten(t *testing.T) {
	now := time.Now()
	s, err := openStore(t.TempDir(), "test.example", func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	sign := func(email string) {
		if _, err := s.accountOf(identity{"https://idp.example", email, email, true}); err != nil {
			t.Fatal(err)
		}
	}
	sign("owner@example.com")
	sign("looker@example.com")
	s.state.Nodes["mac-1"] = nodeRecord{Account: "owner@example.com"}
	now = now.Add(ownerKept + time.Minute)
	sign("new@example.com")
	if _, kept := s.state.Owners["owner@example.com"]; len(s.state.Owners) != 2 || !kept {
		t.Fatal(s.state.Owners)
	}
}

func TestProvidersWithoutAChoiceOfAccounts(t *testing.T) {
	n, gate, idp := startSite(t)
	n.ownerBrowser(gate, idp, "li.lei@example.com")
	if idp.prompt != promptAccount {
		t.Fatal(idp.prompt)
	}
	idp.plain = true
	n.ownerBrowser(gate, idp, "li.lei@example.com")
	if idp.prompt != promptLogin {
		t.Fatal(idp.prompt)
	}
	person, err := n.relay.InviteVisitor("Neo", "alice", "web", "Li Lei", "li.lei@example.com")
	if err != nil {
		t.Fatal(err)
	}
	address, _, _ := strings.Cut(person.Link, "/.pillars")
	visitor := newBrowser(t, gate, strings.TrimSuffix(address, "/"))
	if last := visitor.follow(visitor.origin+gatePrefix+"login?switch", idp); last != "/" || idp.prompt != promptLogin {
		t.Fatal(last, idp.prompt)
	}
}
