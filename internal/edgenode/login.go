package edgenode

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Visitors invited by email sign in with an OpenID Connect provider. A provider
// accepts only registered return addresses, but every shared page has its own
// host name. So the provider always returns to loginHost, which passes the
// answer on to the page that asked. Only the browser that started there holds
// what is needed to finish: state, nonce and PKCE verifier are in its cookie.

const (
	backupCallback = "callback/backup"
	loginHost      = "login" // page names always end in -RANDOM, so none is called this
	loginAttempt   = 10 * time.Minute
	loginLifetime  = 12 * time.Hour
	promptAccount  = "select_account"
	promptLogin    = "login"
	maxLoginsKept  = 5 // browsers per person; signing in on one more ends the oldest
	providerLimit  = 10 * time.Second
	probeLimit     = 3 * time.Second  // how long people wait before the backup takes over
	probeLifetime  = 15 * time.Second // how long one answer about the first provider counts
	loginRefused   = "refused"        // signed in, but not on the list
	loginFailed    = "failed"
	loginUnchecked = "unverified" // the provider does not vouch for the address
	loginTaken     = "taken"      // the address has the account of somebody else
)

// LoginConfig names the OpenID Connect provider. It is off without an issuer.
// Without a secret the relay is a public client, which PKCE protects.
type LoginConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
}

// loginSession is one browser of a visitor who signed in.
type loginSession struct {
	Hash      []byte    `json:"hash"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type loginProvider struct {
	config   LoginConfig
	callback string
	client   *http.Client
	mu       sync.Mutex
	found    *oidc.Provider

	probeMu  sync.Mutex
	probed   time.Time
	probeErr error
}

// newLoginProvider prepares a provider. Each one returns to an address of its
// own, so an answer from one is never taken for an answer from the other.
func newLoginProvider(config LoginConfig, scheme, suffix, callback string) (*loginProvider, error) {
	if suffix == "" {
		return nil, errors.New("signing in needs the page server for visitors; start the relay with --visitors")
	}
	issuer, err := url.Parse(config.Issuer)
	if err != nil || issuer.Host == "" || config.ClientID == "" ||
		(issuer.Scheme != "https" && (issuer.Scheme != "http" || issuer.Hostname() != "localhost")) {
		return nil, errors.New("signing in needs an issuer that starts with https:// and a client ID")
	}
	return &loginProvider{config: config, callback: scheme + "://" + loginHost + "." + suffix + gatePrefix + callback, client: &http.Client{Timeout: providerLimit}}, nil
}

// discover asks the provider for its addresses when first needed, so the relay
// starts, and everything else works, while the provider is down.
func (l *loginProvider) discover() (*oidc.Provider, *oauth2.Config, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.found == nil {
		// The provider keeps this context to refresh its keys later.
		found, err := oidc.NewProvider(oidc.ClientContext(context.Background(), l.client), l.config.Issuer)
		if err != nil {
			return nil, nil, err
		}
		l.found = found
	}
	endpoint := l.found.Endpoint()
	if l.config.ClientSecret == "" {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return l.found, &oauth2.Config{ClientID: l.config.ClientID, ClientSecret: l.config.ClientSecret, Endpoint: endpoint,
		RedirectURL: l.callback, Scopes: []string{oidc.ScopeOpenID, "email"}}, nil
}

// signOutPage is where people end their session at the provider itself (OpenID
// Connect RP-Initiated Logout); empty if the provider names no such page.
func (l *loginProvider) signOutPage() string {
	found, _, err := l.discover()
	if err != nil {
		return ""
	}
	var named struct {
		Page string `json:"end_session_endpoint"`
	}
	page := &url.URL{}
	if err = found.Claims(&named); err == nil {
		page, err = url.Parse(named.Page)
	}
	if err != nil || page.Host == "" {
		return ""
	}
	query := page.Query()
	query.Set("client_id", l.config.ClientID)
	page.RawQuery = query.Encode()
	return page.String()
}

// answers asks whether the provider is up. Unlike discover it does not rely on
// what was learned earlier, because an outage starts after that.
func (l *loginProvider) answers(now time.Time) error {
	l.probeMu.Lock()
	defer l.probeMu.Unlock()
	if !l.probed.IsZero() && now.Sub(l.probed) < probeLifetime {
		return l.probeErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeLimit)
	defer cancel()
	l.probed, l.probeErr = now, l.probe(ctx)
	return l.probeErr
}

func (l *loginProvider) probe(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(l.config.Issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return err
	}
	response, err := l.client.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the provider answered %s", response.Status)
	}
	return nil
}

// chooseLogin picks the backup if the person asked for it or the first provider
// is down.
func (r *Relay) chooseLogin(backup bool) (*loginProvider, bool) {
	if r.backupLogin == nil {
		return r.login, false
	}
	if !backup {
		err := r.login.answers(r.config.now())
		if err == nil {
			return r.login, false
		}
		r.config.Log.Warn("the login provider does not answer; using the backup", "error", err)
	}
	return r.backupLogin, true
}

func validEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if parsed, err := mail.ParseAddress(value); err != nil || parsed.Address != value || len(value) > 254 {
		return "", errors.New("this is not an email address")
	}
	return value, nil
}

// attempt is what the browser keeps while its user is at the provider.
type attempt struct {
	State, Nonce, Verifier string
	Backup                 bool            // which provider was asked
	Prompt                 string          `json:",omitempty"` // how it was told to ask which account
	Connect                *connectRequest `json:",omitempty"` // set when a computer asked, not a page
	Device                 string          `json:",omitempty"` // the code of a computer without a screen
	Mine                   bool            `json:",omitempty"` // an owner opens the list of their computers
}

func (a attempt) matches(state string) bool {
	return a.State != "" && sameHash(hashSecret(a.State), hashSecret(state))
}

// takeAttempt reads what the browser kept and makes it forget.
func (r *Relay) takeAttempt(w http.ResponseWriter, request *http.Request) (started attempt) {
	if cookie, err := request.Cookie(r.attemptCookie()); err == nil {
		if raw, decodeErr := base64.RawURLEncoding.DecodeString(cookie.Value); decodeErr == nil {
			_ = json.Unmarshal(raw, &started)
		}
	}
	r.setGateCookie(w, r.attemptCookie(), "", 0)
	return started
}

func (r *Relay) attemptCookie() string {
	if r.visitorScheme == "https" {
		return "__Host-pillars_login" // so that other shared pages cannot set it
	}
	return "pillars_login"
}

func (r *Relay) setGateCookie(w http.ResponseWriter, name, value string, age time.Duration) {
	seconds := int(age / time.Second)
	if value == "" {
		seconds = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: r.visitorScheme == "https", SameSite: http.SameSiteLaxMode, MaxAge: seconds})
}

func gateRedirect(w http.ResponseWriter, target string) {
	pageHeaders(w)
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusSeeOther)
}

func endLogin(w http.ResponseWriter, result string) {
	gateRedirect(w, gatePrefix+"enter?login="+result)
}

// signinPage finds the page people sign in to at this address. It returns the
// relay's own record of the host, so a redirect never repeats what a browser sent.
func (r *Relay) signinPage(host string) (string, bool) {
	if r.login == nil {
		return "", false
	}
	_, grant, ok := r.store.findVisitor(host, func(v visitor) bool { return v.Email != "" })
	return grant.Host, ok
}

// outsideState is what a browser without access hears.
func (r *Relay) outsideState(request *http.Request) string {
	if _, ok := r.signinPage(r.pageName(request)); ok {
		return "sign-in"
	}
	return "closed"
}

func (r *Relay) serveLoginStart(w http.ResponseWriter, request *http.Request) {
	host, ok := r.signinPage(r.pageName(request))
	if !ok {
		explain(w, request, http.StatusNotFound, "closed")
		return
	}
	if !r.beginLogin(w, host, attempt{}, request.URL.Query()) {
		endLogin(w, loginFailed)
	}
}

// beginLogin sends the browser to a provider. It writes nothing if the provider
// does not answer.
func (r *Relay) beginLogin(w http.ResponseWriter, who string, started attempt, query url.Values) bool {
	address, ok := r.loginAddress(w, who, started, query)
	if ok {
		gateRedirect(w, address)
	}
	return ok
}

// loginAddress prepares a sign-in and sets its cookie. The state is who asked and
// a fresh random part.
func (r *Relay) loginAddress(w http.ResponseWriter, who string, started attempt, query url.Values) (string, bool) {
	login, backup := r.chooseLogin(query.Has("backup"))
	_, config, err := login.discover()
	if err != nil {
		r.config.Log.Error("the login provider does not answer", "error", err)
		return "", false
	}
	random, _ := newSecret()
	nonce, _ := newSecret()
	state := who + "." + random
	started.State = state
	started.Nonce, started.Verifier, started.Backup = nonce, oauth2.GenerateVerifier(), backup
	if query.Has("switch") {
		started.Prompt = promptAccount
	}
	raw, _ := json.Marshal(started)
	r.setGateCookie(w, r.attemptCookie(), base64.RawURLEncoding.EncodeToString(raw), loginAttempt)
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(started.Verifier)}
	if started.Prompt != "" {
		options = append(options, oauth2.SetAuthURLParam("prompt", started.Prompt))
	}
	return config.AuthCodeURL(state, options...), true
}

// askAgain handles providers that refuse to offer a choice of accounts. Asking
// people to sign in anew serves the same purpose. It is not the first choice,
// because other providers refuse that one.
func (r *Relay) askAgain(w http.ResponseWriter, who string, started attempt, query url.Values) bool {
	if started.Prompt != promptAccount || query.Get("error") != "invalid_request" {
		return false
	}
	started.Prompt = promptLogin
	again := url.Values{}
	if started.Backup {
		again.Set("backup", "1")
	}
	return r.beginLogin(w, who, started, again)
}

// serveLoginCallback only passes the answer on. The page it goes to is served by
// this relay, never by the shared program, and cannot use an answer it did not
// ask for.
func (r *Relay) serveLoginCallback(w http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	asked, _, _ := strings.Cut(query.Get("state"), ".")
	if asked == connectHost && r.accountsOpen(request) {
		r.finishConnect(w, request)
		return
	}
	host, ok := r.signinPage(asked)
	if r.pageName(request) != loginHost || !ok {
		explain(w, request, http.StatusNotFound, "closed")
		return
	}
	pass := url.Values{"state": {query.Get("state")}, "code": {query.Get("code")}, "error": {clip(query.Get("error"))}}
	if request.URL.Path == gatePrefix+backupCallback {
		pass.Set("backup", "1")
	}
	gateRedirect(w, r.visitorScheme+"://"+host+"."+r.visitorSuffix+gatePrefix+"finish?"+pass.Encode())
}

func (r *Relay) serveLoginFinish(w http.ResponseWriter, request *http.Request) {
	if r.login == nil {
		http.NotFound(w, request)
		return
	}
	// Always answered with a redirect: scripts of the shared page could read the
	// address of a page that stays open.
	host, query := r.pageName(request), request.URL.Query()
	started := r.takeAttempt(w, request)
	ours := started.matches(query.Get("state")) && strings.HasPrefix(started.State, host+".") && started.Backup == query.Has("backup")
	if ours && r.askAgain(w, host, started, query) {
		return
	}
	if !ours || query.Get("code") == "" {
		endLogin(w, loginFailed)
		return
	}
	login, browser := r.login, describeBrowser(request.UserAgent())
	if started.Backup {
		if login = r.backupLogin; login == nil {
			endLogin(w, loginFailed)
			return
		}
		browser += ", backup provider"
	}
	who, err := login.redeem(request.Context(), query.Get("code"), started)
	if err != nil {
		r.config.Log.Warn("a sign-in failed", "error", err)
		endLogin(w, loginFailed)
		return
	}
	if !who.verified {
		endLogin(w, loginUnchecked)
		return
	}
	person, session, err := r.store.openLogin(host, who.email, browser)
	switch {
	case errors.Is(err, errNotInvited):
		if _, grant, ok := r.store.findVisitor(host, func(visitor) bool { return true }); ok {
			r.record(byVisitor, who.email, "login-refused", grant.Node, grant.Share, browser)
		}
		endLogin(w, loginRefused)
	case err != nil:
		r.config.Log.Error("cannot save a sign-in", "error", err)
		endLogin(w, loginFailed)
	default:
		r.setGateCookie(w, r.gateCookie(), session, loginLifetime)
		r.record(byVisitor, person.Name, "signed-in", person.Node, person.Share, browser)
		gateRedirect(w, "/")
	}
}

// identity is whom a provider vouches for. Issuer and subject name the person for
// good; an email address can be given to somebody else later.
type identity struct {
	issuer, subject, email string
	verified               bool
}

func (l *loginProvider) redeem(ctx context.Context, code string, started attempt) (who identity, err error) {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, l.client), providerLimit)
	defer cancel()
	provider, config, err := l.discover()
	if err != nil {
		return who, err
	}
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(started.Verifier))
	if err != nil {
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) {
			err = fmt.Errorf("the provider refused the code: %s", clip(refused.ErrorCode))
		}
		return who, err
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return who, errors.New("the provider sent no ID token")
	}
	proof, err := provider.Verifier(&oidc.Config{ClientID: l.config.ClientID}).Verify(ctx, raw)
	if err != nil {
		return who, err
	}
	if proof.Subject == "" {
		return who, errors.New("the ID token names nobody")
	}
	if proof.Nonce != started.Nonce {
		return who, errors.New("the ID token belongs to another sign-in")
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if err = proof.Claims(&claims); err != nil {
		return who, err
	}
	// Many providers leave the address out of the ID token and give it only here.
	if claims.Email == "" && provider.UserInfoEndpoint() != "" {
		info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
		if err != nil {
			return who, fmt.Errorf("the provider did not say who signed in: %w", err)
		}
		if info.Subject != proof.Subject {
			return who, errors.New("the provider described somebody else")
		}
		claims.Email, claims.Verified = info.Email, info.EmailVerified
	}
	email, err := validEmail(claims.Email)
	return identity{proof.Issuer, proof.Subject, email, claims.Verified && err == nil}, nil
}

var errNotInvited = errors.New("this account is not on the list")

func (s *store) openLogin(host, email, browser string) (visitor, string, error) {
	person, _, ok := s.findVisitor(host, func(v visitor) bool { return v.Email != "" && v.Email == email })
	if !ok {
		return visitor{}, "", errNotInvited
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.state.Visitors[person.ID]
	if !ok {
		return visitor{}, "", errNotInvited // removed in the meantime
	}
	previous := current
	session, hash := newSecret()
	now := s.now().UTC()
	logins := slices.DeleteFunc(slices.Clone(current.Logins), func(l loginSession) bool { return !now.Before(l.ExpiresAt) })
	logins = append(logins, loginSession{Hash: hash, ExpiresAt: now.Add(loginLifetime)})
	current.Logins, current.Browser = logins[max(0, len(logins)-maxLoginsKept):], browser
	if current.OpenedAt == nil {
		current.OpenedAt = &now
	}
	s.state.Visitors[current.ID] = current
	if err := writePrivate(s.path, s.state); err != nil {
		s.state.Visitors[current.ID] = previous
		return visitor{}, "", err
	}
	return current, session, nil
}

// sessionEnd says until when a cookie admits this person. Without a time limit
// of its own, it lasts as long as the approval.
func (v visitor) sessionEnd(hash []byte, grant Grant) (time.Time, bool) {
	if sameHash(v.SessionHash, hash) {
		return grant.ExpiresAt, true
	}
	for _, login := range v.Logins {
		if sameHash(login.Hash, hash) {
			return login.ExpiresAt, true
		}
	}
	return time.Time{}, false
}
