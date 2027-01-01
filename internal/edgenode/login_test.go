package edgenode

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// provider is a small OpenID Connect provider whose user is set by the test.
type provider struct {
	*httptest.Server
	mu       sync.Mutex
	email    string
	verified bool
	nonce    string // overrides the requested nonce
	subject  string // whose account it is; usually made from the address
	issuer   string // what the token claims, if not the truth
	plain    bool   // refuses to offer a choice of accounts
	thin     bool   // gives the address only at the userinfo endpoint
	stranger bool   // the userinfo endpoint describes somebody else
	prompt   string // what the last sign-in asked for
	codes    map[string]url.Values
}

func (p *provider) as(email string, verified bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.email, p.verified, p.nonce, p.subject = email, verified, "", "person "+email
}

func startProvider(t *testing.T) *provider {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &provider{codes: map[string]url.Values{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/auth", "token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/keys", "userinfo_endpoint": p.URL + "/me", "end_session_endpoint": p.URL + "/end?from=relay",
			"id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/me", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		subject := p.subject
		if p.stranger {
			subject = "somebody else"
		}
		if r.Header.Get("Authorization") != "Bearer a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sub": subject, "email": p.email, "email_verified": p.verified})
	})
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.plain && r.URL.Query().Get("prompt") == "select_account" {
			http.Redirect(w, r, r.URL.Query().Get("redirect_uri")+"?"+url.Values{"error": {"invalid_request"}, "state": {r.URL.Query().Get("state")}}.Encode(), http.StatusFound)
			return
		}
		p.prompt = r.URL.Query().Get("prompt")
		code := rand.Text()
		p.codes[code] = r.URL.Query()
		http.Redirect(w, r, r.URL.Query().Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {r.URL.Query().Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		asked, ok := p.codes[r.FormValue("code")]
		delete(p.codes, r.FormValue("code"))
		challenge := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		id, secret, _ := r.BasicAuth()
		w.Header().Set("Content-Type", "application/json")
		if !ok || asked.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(challenge[:]) || id != "pillars" || secret != "TOPSECRET" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		nonce := asked.Get("nonce")
		if p.nonce != "" {
			nonce = p.nonce
		}
		claims := map[string]any{"iss": p.URL, "aud": "pillars", "sub": p.subject, "nonce": nonce, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		if p.issuer != "" {
			claims["iss"] = p.issuer
		}
		if !p.thin {
			claims["email"], claims["email_verified"] = p.email, p.verified
		}
		token, err := jwt.Signed(signer).Claims(claims).Serialize()
		if err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": token})
	})
	p.Server = httptest.NewServer(mux)
	p.URL = strings.Replace(p.URL, "127.0.0.1", "localhost", 1)
	t.Cleanup(p.Close)
	return p
}

// follow goes from one address to the next like a browser and returns the last
// path. Provider addresses are fetched directly, everything else from the gate.
func (b *browser) follow(address string, idp *provider) string {
	b.t.Helper()
	for range 8 {
		client := b.client
		if strings.HasPrefix(address, idp.URL) {
			client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		}
		response, err := client.Get(address)
		if err != nil {
			b.t.Fatal(err)
		}
		response.Body.Close()
		next, err := response.Location()
		if err != nil {
			return response.Request.URL.RequestURI()
		}
		address = next.String()
	}
	b.t.Fatal("too many redirects")
	return ""
}

func startLogin(t *testing.T) (*network, *httptest.Server, *provider) {
	n, _, gate := startPages(t)
	idp := startProvider(t)
	n.stop()
	n.config.Login = LoginConfig{Issuer: idp.URL, ClientID: "pillars", ClientSecret: "TOPSECRET"}
	n.start()
	n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "the page "+r.Header.Get("Cookie"))
	}))
	return n, gate, idp
}

func TestOnlyInvitedAccountsSignIn(t *testing.T) {
	n, gate, idp := startLogin(t)
	person, err := n.relay.InviteVisitor("Neo", "alice", "web", "Li Lei", " Li.Lei@Example.com ")
	if err != nil || strings.Contains(person.Link, "#") || person.Email != "li.lei@example.com" {
		t.Fatal(person, err)
	}
	if _, err = n.relay.InviteVisitor("Neo", "alice", "web", "Other", "li.lei@example.com"); err == nil {
		t.Fatal("one address invited twice")
	}
	if _, err = n.relay.InviteVisitor("Neo", "alice", "web", "Other", "Li <a@b.c>"); err == nil {
		t.Fatal("accepted a display name")
	}
	origin := strings.TrimSuffix(person.Link, "/")
	reads := func(b *browser) bool {
		status, body, _ := b.do("GET", "/", "")
		return status == 200 && body == "the page "
	}
	phone, laptop := newBrowser(t, gate, origin), newBrowser(t, gate, origin)
	if _, body, _ := phone.do("GET", "/", "", "Accept", "text/html"); !strings.Contains(body, `data-state="sign-in"`) {
		t.Fatal(body)
	}

	for _, test := range []struct {
		email    string
		verified bool
		nonce    string
		result   string
	}{{"stranger@example.com", true, "", loginRefused}, {"li.lei@example.com", false, "", loginUnchecked}, {"li.lei@example.com", true, "someone else's", loginFailed}, {"", true, "", loginUnchecked}} {
		idp.as(test.email, test.verified)
		idp.nonce = test.nonce
		if end := phone.follow(origin+"/.pillars/login", idp); end != "/.pillars/enter?login="+test.result || reads(phone) {
			t.Fatal(test, end)
		}
	}
	idp.as("LI.LEI@example.com", true)
	for _, b := range []*browser{phone, laptop} {
		if end := b.follow(origin+"/.pillars/login", idp); end != "/" || !reads(b) {
			t.Fatal(end)
		}
	}

	// Signed-in browsers keep working while the relay restarts, for 12 hours.
	n.stop()
	n.start()
	eventually(t, "the page after a restart", func() bool { return reads(phone) && reads(laptop) })
	if _, err = n.relay.RelinkVisitor("Neo", person.ID); err != nil || reads(phone) || reads(laptop) {
		t.Fatal("still signed in", err)
	}
	if end := phone.follow(origin+"/.pillars/login", idp); end != "/" || !reads(phone) {
		t.Fatal(end)
	}
	if err = n.relay.RemoveVisitor("Neo", person.ID); err != nil || reads(phone) {
		t.Fatal(err)
	}
	record, _ := os.ReadFile(filepath.Join(n.directory, "activity.jsonl"))
	state, _ := os.ReadFile(filepath.Join(n.directory, "relay.json"))
	if !strings.Contains(string(record), `"actor":"stranger@example.com","action":"login-refused"`) || strings.Contains(string(record)+string(state), "TOPSECRET") {
		t.Fatal(string(record))
	}
}

func TestSignInEndsAfterTwelveHours(t *testing.T) {
	n, gate, idp := startLogin(t)
	target := n.relay.Nodes()[0].Shares[0].Target
	if _, err := n.relay.Approve("alice", "web", target, AccessPeople, 0, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	person, _ := n.relay.InviteVisitor("Neo", "alice", "web", "A", "a@example.com")
	origin := strings.TrimSuffix(person.Link, "/")
	idp.as("a@example.com", true)
	b := newBrowser(t, gate, origin)
	b.follow(origin+"/.pillars/login", idp)
	n.clock.advance(loginLifetime - time.Minute)
	if status, _, _ := b.do("GET", "/", ""); status != 200 {
		t.Fatal(status)
	}
	n.clock.advance(2 * time.Minute)
	if status, _, _ := b.do("GET", "/", ""); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
}

func TestSignInCannotBeBorrowed(t *testing.T) {
	n, gate, idp := startLogin(t)
	person, _ := n.relay.InviteVisitor("Neo", "alice", "web", "A", "a@example.com")
	origin := strings.TrimSuffix(person.Link, "/")
	idp.as("a@example.com", true)
	step := func(b *browser, address string) string {
		_, path, _ := strings.Cut(strings.TrimPrefix(address, "http://"), "/")
		_, _, header := b.do("GET", "/"+path, "")
		return header.Get("Location")
	}
	victim := newBrowser(t, gate, origin)
	atProvider := step(victim, origin+"/.pillars/login")
	response, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(atProvider)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	callback := response.Header.Get("Location")
	if !strings.HasPrefix(callback, "http://login.localhost:8447/.pillars/callback?") {
		t.Fatal(callback)
	}
	finish := step(newBrowser(t, gate, "http://login.localhost:8447"), callback)
	if !strings.HasPrefix(finish, origin+"/.pillars/finish?") {
		t.Fatal(finish)
	}
	// An answer is worth nothing in a browser that did not ask.
	if end := step(newBrowser(t, gate, origin), finish); end != "/.pillars/enter?login=failed" {
		t.Fatal(end)
	}
	if end := step(victim, finish); end != "/" {
		t.Fatal(end)
	}
	if end := step(victim, finish); end != "/.pillars/enter?login=failed" {
		t.Fatal("used twice", end)
	}
	// The passing-on address leads nowhere but to pages where people sign in.
	for _, state := range []string{"", "evil.example", "evil.example/.x", "login.x", "alice"} {
		b := newBrowser(t, gate, "http://login.localhost:8447")
		if status, _, header := b.do("GET", "/.pillars/callback?code=c&state="+url.QueryEscape(state), ""); status != http.StatusNotFound || header.Get("Location") != "" {
			t.Fatal(state, status, header)
		}
	}
	if status, _, _ := newBrowser(t, gate, origin).do("GET", strings.TrimPrefix(callback, "http://login.localhost:8447"), ""); status != http.StatusNotFound {
		t.Fatal("answered at another name", status)
	}
}

func TestProviderOutageOnlyStopsNewSignIns(t *testing.T) {
	n, gate, idp := startLogin(t)
	person, _ := n.relay.InviteVisitor("Neo", "alice", "web", "A", "a@example.com")
	origin := strings.TrimSuffix(person.Link, "/")
	idp.Close()
	if end := newBrowser(t, gate, origin).follow(origin+"/.pillars/login", idp); end != "/.pillars/enter?login=failed" {
		t.Fatal(end)
	}
	linked, secret, _ := n.visitor(gate, "B")
	if state := linked.state("/.pillars/open", secret); state != "open" {
		t.Fatal(state)
	}
	if status, _, _ := linked.do("GET", "/", ""); status != 200 {
		t.Fatal(status)
	}
	for _, bad := range []LoginConfig{{Issuer: "https://idp.example"}, {ClientID: "x"}, {Issuer: "http://idp.example", ClientID: "x"}, {ClientSecret: "x"}} {
		if _, err := newLoginProvider(bad, "https", "share.example", "callback"); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestBackupProviderTakesOverAndHandsBack(t *testing.T) {
	n, gate, first := startLogin(t)
	second := startProvider(t)
	n.stop()
	n.config.LoginBackup = LoginConfig{Issuer: second.URL, ClientID: "pillars", ClientSecret: "TOPSECRET"}
	n.start()
	person, _ := n.relay.InviteVisitor("Neo", "alice", "web", "A", "a@example.com")
	origin := strings.TrimSuffix(person.Link, "/")
	first.as("a@example.com", true)
	second.as("a@example.com", true)
	// ask returns the provider a fresh browser is sent to.
	ask := func(address string) (*browser, string) {
		b := newBrowser(t, gate, origin)
		_, _, header := b.do("GET", address, "")
		return b, header.Get("Location")
	}
	// finish goes on from the provider and says where the browser ends.
	finish := func(b *browser, at string, idp *provider) string { return b.follow(at, idp) }

	b, at := ask("/.pillars/login")
	if !strings.HasPrefix(at, first.URL) || finish(b, at, first) != "/" {
		t.Fatal("the first provider was not used", at)
	}
	// A provider can answer and still have a broken login, so people can choose.
	b, at = ask("/.pillars/login?switch&backup")
	if !strings.HasPrefix(at, second.URL) || finish(b, at, second) != "/" {
		t.Fatal("the backup cannot be chosen", at)
	}

	// The first provider goes down after it was in use, and comes back.
	handler := first.Config.Handler
	first.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	n.clock.advance(probeLifetime)
	b, at = ask("/.pillars/login")
	if !strings.HasPrefix(at, second.URL) || finish(b, at, second) != "/" {
		t.Fatal("the backup did not take over", at)
	}
	second.as("stranger@example.com", true)
	b, at = ask("/.pillars/login")
	if end := finish(b, at, second); end != "/.pillars/enter?login="+loginRefused {
		t.Fatal("the backup admits people who are not invited", end)
	}
	first.Config.Handler = handler
	n.clock.advance(probeLifetime)
	if _, at = ask("/.pillars/login"); !strings.HasPrefix(at, first.URL) {
		t.Fatal("the first provider was not used again", at)
	}
	record, _ := os.ReadFile(filepath.Join(n.directory, "activity.jsonl"))
	if strings.Count(string(record), "backup provider") != 3 {
		t.Fatal(string(record))
	}
}

func TestAnswersStayWithTheProviderThatWasAsked(t *testing.T) {
	n, gate, first := startLogin(t)
	second := startProvider(t)
	n.stop()
	n.config.LoginBackup = LoginConfig{Issuer: second.URL, ClientID: "pillars", ClientSecret: "TOPSECRET"}
	n.start()
	person, _ := n.relay.InviteVisitor("Neo", "alice", "web", "A", "a@example.com")
	origin := strings.TrimSuffix(person.Link, "/")
	first.as("a@example.com", true)
	b := newBrowser(t, gate, origin)
	_, _, header := b.do("GET", "/.pillars/login", "")
	at, _ := url.Parse(header.Get("Location"))
	query := at.Query()
	query.Set("redirect_uri", query.Get("redirect_uri")+"/backup")
	at.RawQuery = query.Encode()
	if end := b.follow(at.String(), first); end != "/.pillars/enter?login="+loginFailed {
		t.Fatal(end)
	}
}

func TestBackupProviderNeedsItsOwnIssuer(t *testing.T) {
	n, _, first := startLogin(t)
	n.stop()
	for _, bad := range []RelayConfig{{LoginBackup: n.config.Login}, {Login: n.config.Login, LoginBackup: n.config.Login}, {Login: n.config.Login, LoginBackup: LoginConfig{Issuer: "https://idp.example"}}} {
		config := n.config
		config.Login, config.LoginBackup = bad.Login, bad.LoginBackup
		if relay, err := NewRelay(config); err == nil {
			relay.socket.Close()
			t.Error("accepted", bad.LoginBackup, first.URL)
		}
	}
	n.start()
}
