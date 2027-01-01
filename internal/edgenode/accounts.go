package edgenode

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

// Anyone with an account at the login provider may connect a few computers
// without an operator's invitation. The program on the computer opens the
// browser, which returns to a port on the same computer (RFC 8252). What comes
// back is a short-lived code that only the program that asked can use.
//
// No operator watches these computers, so they are limited: only web pages, only
// for single people with a personal link, and only for a while.

const (
	connectHost        = "connect" // where page names stand in a sign-in's state; those always end in -RANDOM
	connectLifetime    = time.Minute
	maxConnects        = 1000
	appReturn          = "org.amocls.pillars://signed-in" // the phone app's sign-in window waits for this
	accountInviteTTL   = 10 * time.Minute
	maxAccountNodes    = 200 // computers connected by account, all accounts together
	accountShareTTL    = 7 * 24 * time.Hour
	accountRenewBefore = 24 * time.Hour
	maxAccountPeople   = 10 // per shared page
)

var (
	errAccountLimit   = errors.New("this account already has as many computers as it may connect; leave the network on one of them first")
	errAccountBlocked = errors.New("this account may not connect computers")
	errAccountFull    = errors.New("no more computers can be connected right now; try again later")
	errUnverified     = errors.New("the email address of this account is not verified; verify it, then sign in again")
	errAccountTaken   = errors.New("this email address belongs to another account here; ask the network operator")
	errAccountsOnly   = errors.New("only a computer connected with an account can do this; ask the network operator")

	connectChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	connectState     = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	connectSystems   = map[string]string{"darwin": "mac", "windows": "windows", "linux": "linux"}
)

// connectRequest is what the program on the computer, or the app on a phone,
// asked for.
type connectRequest struct {
	Challenge, State, System string
	Port                     int
	App                      bool   `json:",omitempty"` // the owner's phone: it sees the computers and is not one
	Site                     string `json:",omitempty"` // the address of a website that does the same
	Network                  string `json:",omitempty"` // this relay, as that website knows it
}

// connectGrant is a finished sign-in that waits for the program to pick it up.
type connectGrant struct {
	account, challenge, system string
	app                        bool
	site                       string
	expires                    time.Time
}

func (r *Relay) accountsOpen(request *http.Request) bool {
	return r.config.AccountComputers > 0 && r.pageName(request) == loginHost
}

func (r *Relay) serveConnect(w http.ResponseWriter, request *http.Request) {
	if !r.accountsOpen(request) {
		explain(w, request, http.StatusNotFound, "closed")
		return
	}
	query := request.URL.Query()
	port, _ := strconv.Atoi(query.Get("port"))
	asked := connectRequest{Challenge: query.Get("challenge"), State: query.Get("state"), System: connectSystems[query.Get("system")], Port: port}
	asked.App = request.URL.Path == mineApp
	if request.URL.Path == mineSite {
		// Only an address the operator wrote down, letter for letter.
		if asked.Site = query.Get("site"); !slices.Contains(r.config.Sites, asked.Site) {
			explain(w, request, http.StatusForbidden, "connect-failed")
			return
		}
		asked.Network = r.visitorScheme + "://" + loginHost + "." + r.visitorSuffix
	}
	if (!asked.App && asked.Site == "" && (port < 1024 || port > 65535)) || !connectChallenge.MatchString(asked.Challenge) || !connectState.MatchString(asked.State) {
		explain(w, request, http.StatusBadRequest, "connect-failed")
		return
	}
	if !r.beginLogin(w, connectHost, attempt{Connect: &asked}, query) {
		asked.answer(w, "error", loginFailed)
	}
}

// answer returns the browser to the program. Every part was checked when the
// program asked, and the target is always this same computer or phone.
func (c *connectRequest) answer(w http.ResponseWriter, name, value string) {
	target := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(c.Port)) + "/"
	if c.App {
		target = appReturn
	}
	separator := "?"
	values := url.Values{"state": {c.State}, name: {value}}
	if c.Site != "" {
		target, separator = c.Site, "#" // browsers do not send this part to the website's server
		// Says who answers, so that no other network can pass this answer off as its own.
		values.Set("network", c.Network)
	}
	gateRedirect(w, target+separator+values.Encode())
}

func (r *Relay) finishConnect(w http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	started := r.takeAttempt(w, request)
	if (started.Connect == nil && started.Device == "" && !started.Mine) || !started.matches(query.Get("state")) || started.Backup != (request.URL.Path == gatePrefix+backupCallback) {
		explain(w, request, http.StatusBadRequest, "connect-failed")
		return
	}
	if r.askAgain(w, connectHost, started, query) {
		return
	}
	login := r.login
	if started.Backup {
		login = r.backupLogin
	}
	if query.Get("code") == "" || login == nil { // for example, the person pressed cancel
		switch {
		case started.Mine:
			servePageState(w, http.StatusOK, "mine.html", loginFailed)
			return
		case started.Device != "":
			servePageState(w, http.StatusOK, "device.html", loginFailed)
			return
		}
		started.Connect.answer(w, "error", loginFailed)
		return
	}
	who, err := login.redeem(request.Context(), query.Get("code"), started)
	email, verified := who.email, who.verified
	if err == nil && verified {
		email, err = r.store.accountOf(who)
	}
	problem := loginFailed
	if errors.Is(err, errAccountTaken) {
		problem = loginTaken
	}
	if started.Mine {
		r.finishMine(w, email, verified, problem, err)
		return
	}
	if started.Device != "" {
		state := problem
		if err != nil {
			r.config.Log.Warn("an account sign-in failed", "error", err)
		} else {
			state = r.finishDevice(started.Device, email, verified)
		}
		servePageState(w, http.StatusOK, "device.html", state)
		return
	}
	switch {
	case err != nil:
		r.config.Log.Warn("an account sign-in failed", "error", err)
		started.Connect.answer(w, "error", problem)
	case !verified:
		started.Connect.answer(w, "error", loginUnchecked)
	default:
		started.Connect.answer(w, "code", r.keepConnect(email, *started.Connect))
	}
}

func (r *Relay) keepConnect(account string, asked connectRequest) string {
	code, hash := newSecret()
	now := r.config.now()
	r.connectMu.Lock()
	defer r.connectMu.Unlock()
	maps.DeleteFunc(r.connects, func(_ string, c connectGrant) bool { return !now.Before(c.expires) })
	if len(r.connects) < maxConnects { // otherwise the code is simply not accepted
		r.connects[string(hash)] = connectGrant{account, asked.Challenge, asked.System, asked.App, asked.Site, now.Add(connectLifetime)}
	}
	return code
}

// serveConnectCode swaps the code for an invitation.
func (r *Relay) serveConnectCode(w http.ResponseWriter, request *http.Request) {
	if granted, ok := r.takeConnect(w, request, connectRequest{}); ok {
		r.replyInvitation(w, granted.account, granted.system)
	}
}

// serveAppCode swaps the code for the same session a browser gets.
func (r *Relay) serveAppCode(w http.ResponseWriter, request *http.Request) {
	if granted, ok := r.takeConnect(w, request, connectRequest{App: true}); ok {
		r.owners.begin(w, granted.account, r.visitorScheme == "https")
		reply(w, http.StatusOK, map[string]string{"account": granted.account})
	}
}

// takeConnect spends a code. Only programs call it, and only the one that knows
// the verifier behind the challenge gets an answer. A code for one kind of
// program is worth nothing to another.
func (r *Relay) takeConnect(w http.ResponseWriter, request *http.Request, by connectRequest) (connectGrant, bool) {
	var input struct{ Code, Verifier string }
	if !r.accountsOpen(request) || request.Header.Get("Origin") != siteOrigin(by.Site) || !readBody(w, request, &input) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return connectGrant{}, false
	}
	key := string(hashSecret(input.Code))
	r.connectMu.Lock()
	granted, ok := r.connects[key]
	delete(r.connects, key)
	r.connectMu.Unlock()
	challenge := sha256.Sum256([]byte(input.Verifier))
	if !ok || granted.app != by.App || granted.site != by.Site || !r.config.now().Before(granted.expires) || granted.challenge != base64.RawURLEncoding.EncodeToString(challenge[:]) {
		replyError(w, http.StatusForbidden, errors.New("the sign-in expired; try again"))
		return connectGrant{}, false
	}
	return granted, true
}

func (r *Relay) replyInvitation(w http.ResponseWriter, account, system string) {
	invite, err := r.inviteAccount(account, system)
	if err != nil {
		r.config.Log.Warn("an account cannot connect a computer", "error", err)
		if !errors.Is(err, errAccountLimit) && !errors.Is(err, errAccountBlocked) && !errors.Is(err, errAccountFull) {
			err = errors.New("the network could not save the registration; try again")
		}
		replyError(w, http.StatusForbidden, err)
		return
	}
	reply(w, http.StatusOK, map[string]string{"invitation": invite.Code, "account": account})
}

// inviteAccount names the computer itself: the name is part of public page
// addresses, and a computer's own name often contains that of its owner.
func (r *Relay) inviteAccount(account, system string) (InviteResult, error) {
	if system == "" {
		system = "computer"
	}
	raw := make([]byte, 5)
	_, _ = rand.Read(raw)
	node := system + "-" + strings.ToLower(base32.StdEncoding.EncodeToString(raw))
	if err := r.store.makeRoom(account, r.config.AccountComputers); err != nil {
		return InviteResult{}, err
	}
	token, expires, err := r.store.invite(node, account, accountInviteTTL)
	if err != nil {
		return InviteResult{}, err
	}
	code, err := Invite{Node: node, Endpoints: r.config.Endpoints, Authority: r.store.state.AuthorityDER, Token: token, ExpiresAt: expires}.Encode()
	return InviteResult{Node: node, Code: code, ExpiresAt: expires}, err
}

// makeRoom checks the limits and forgets invitations nobody can or will use:
// expired ones, and earlier ones of the same account.
func (s *store) makeRoom(account string, limit int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Blocked[account] {
		return errAccountBlocked
	}
	own, all := 0, 0
	for _, node := range s.state.Nodes {
		if node.Account != "" {
			all++
		}
		if node.Account == account {
			own++
		}
	}
	maps.DeleteFunc(s.state.Invites, func(_ string, invite inviteRecord) bool {
		return invite.Account != "" && len(invite.UsedBy) == 0 && (invite.Account == account || !s.now().Before(invite.ExpiresAt))
	})
	for _, invite := range s.state.Invites {
		if invite.Account != "" && len(invite.UsedBy) == 0 {
			all++
		}
	}
	switch {
	case own >= limit:
		return errAccountLimit
	case all >= maxAccountNodes:
		return errAccountFull
	}
	return nil
}

func (s *store) account(node string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Nodes[node].Account
}

// block also returns the account's computers and unused invitations.
func (s *store) block(account string, blocked bool) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Blocked == nil {
		s.state.Blocked = map[string]bool{}
	}
	var names []string
	if delete(s.state.Blocked, account); !blocked {
		delete(s.state.Owners, account) // whoever has the address now may have the account
	} else {
		s.state.Blocked[account] = true
		for name, node := range s.state.Nodes {
			if node.Account == account {
				names = append(names, name)
			}
		}
		for name, invite := range s.state.Invites {
			if invite.Account == account && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names, writePrivate(s.path, s.state)
}

// BlockAccount removes everything an account connected and keeps it out.
func (r *Relay) BlockAccount(account string, blocked bool) error {
	account, err := validEmail(account)
	if err != nil {
		return err
	}
	names, err := r.store.block(account, blocked)
	failures := []error{err}
	for _, name := range names {
		failures = append(failures, r.Revoke(name))
	}
	return errors.Join(failures...)
}

// askRequest is one question from a computer outside its session, so that every
// among-node command can ask it.
type askRequest struct {
	Do      string `json:"do"` // leave, link, unlink, publish or unpublish
	Share   string `json:"share,omitempty"`
	Seconds int64  `json:"seconds,omitempty"` // how long to publish
}
type askResponse struct {
	Network *NetworkView  `json:"network,omitempty"`
	Error   string        `json:"error,omitempty"`
	Link    *VisitorLink  `json:"link,omitempty"`
	Public  *PublicStatus `json:"public,omitempty"`
}

func (r *Relay) serveAsk(ctx context.Context, connection *quic.Conn) {
	node, public, ok := r.identify(connection)
	if !ok || !r.store.authorized(node, public) {
		connection.CloseWithError(closeRevoked, "this computer is not registered")
		return
	}
	r.oneRequest(ctx, connection, func(stream *quic.Stream) any {
		var request askRequest
		if readMessage(stream, &request) != nil {
			return nil
		}
		answer, err := r.answerAsk(node, request)
		if err != nil {
			return askResponse{Error: err.Error()}
		}
		return answer
	})
}

func (r *Relay) answerAsk(node string, request askRequest) (askResponse, error) {
	none := askResponse{}
	if request.Do == "network" {
		view, err := r.networkFor(node)
		return askResponse{Network: view}, err
	}
	// An operator who lets a computer publish also lets its owner make links.
	if r.store.account(node) == "" && (request.Do == "leave" || !r.store.mayPublish(node)) {
		if request.Do == "publish" {
			return none, errPublicOff
		}
		return none, errAccountsOnly
	}
	switch request.Do {
	case "leave":
		r.record(byComputer, node, "computer-left", node, "", "")
		return none, r.Revoke(node)
	case "link":
		link, err := r.linkForOwner(node, request.Share)
		return askResponse{Link: link}, err
	case "publish":
		grant, err := r.publishForOwner(node, request.Share, time.Duration(min(request.Seconds, int64(MaxGrantTTL/time.Second)))*time.Second)
		return askResponse{Public: r.publicStatus(grant)}, err
	case "unpublish":
		return none, r.unpublish(node, request.Share)
	case "unlink":
		err := r.Withdraw(node, request.Share)
		if err == nil {
			r.record(byComputer, node, "links-removed", node, request.Share, "")
		}
		return none, err
	}
	return none, errors.New("the network does not know this request; update the relay")
}

// linkForOwner opens a page for one more person.
func (r *Relay) linkForOwner(node, share string) (*VisitorLink, error) {
	people := r.store.visitors(node, share)
	if grant, active := r.store.grant(node, share); !active || grant.Target != r.offered(node, share) {
		people = nil // a new approval starts with an empty list
	}
	if len(people) >= maxAccountPeople {
		return nil, fmt.Errorf("at most %d people can have a link; take all links back to start again", maxAccountPeople)
	}
	if _, err := r.approveForOwner(node, share, r.config.now().Add(accountRenewBefore)); err != nil {
		return nil, err
	}
	name := ""
	for number := 1; name == "" || slices.ContainsFunc(people, func(v visitor) bool { return v.Name == name }); number++ {
		name = fmt.Sprintf("Guest %d", number)
	}
	person, secret, grant, err := r.store.addVisitor(node, share, name, "", node)
	if err != nil {
		return nil, err
	}
	r.record(byComputer, node, "visitor-invited", node, share, person.Name)
	link := r.visitorLink(person, secret, grant)
	return &link, nil
}
