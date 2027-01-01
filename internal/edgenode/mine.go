package edgenode

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// "My Pillars" shows the owner of an account their computers, on a phone or any
// other browser. It can close what a computer shares and give out links to
// services that the computer already offers. It cannot offer a new one: that is
// decided on the computer, so a stolen sign-in opens nothing its owner did not
// choose to share.

const (
	minePage = gatePrefix + "mine"
	mineApp  = minePage + "/app" // the phone app signs in here, then asks what the page asks
)

var errNotYours = errors.New("this computer or person is no longer in your account")

// MyComputer is what the page shows about one computer.
type MyComputer struct {
	Name     string    `json:"name"`
	Online   bool      `json:"online"`
	Platform string    `json:"platform,omitempty"`
	Shares   []MyShare `json:"shares"`
}
type MyShare struct {
	Name      string        `json:"name"`
	Offered   bool          `json:"offered"` // by the computer, now
	Down      bool          `json:"down,omitempty"`
	Open      bool          `json:"open"` // somebody may open it
	ExpiresAt *time.Time    `json:"expiresAt,omitempty"`
	People    []MyPerson    `json:"people"`
	Public    *PublicStatus `json:"public,omitempty"`
}
type MyPerson struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	State    string     `json:"state"` // unopened, watching or away
	LastSeen *time.Time `json:"lastSeen,omitempty"`
}

type mineInput struct{ Node, Share, Person string }

func (r *Relay) mineCookie() string {
	if r.visitorScheme == "https" {
		return "__Host-pillars_mine" // so that shared pages cannot set it
	}
	return "pillars_mine"
}

func (r *Relay) myComputers(account string) []MyComputer {
	mine := []MyComputer{}
	for _, node := range r.Nodes() {
		if node.Account != account {
			continue
		}
		computer := MyComputer{Name: node.Name, Online: node.Online, Platform: node.Platform, Shares: []MyShare{}}
		for _, share := range node.Shares {
			item := MyShare{Name: share.Name, Offered: node.Online && share.State != "withdrawn-by-owner", Down: share.Down,
				Open: share.Access != "" && share.State != "changed", ExpiresAt: share.ExpiresAt, People: []MyPerson{}, Public: share.Public}
			for _, person := range share.Visitors {
				item.People = append(item.People, MyPerson{ID: person.ID, Name: person.Name, State: person.State, LastSeen: person.LastSeen})
			}
			computer.Shares = append(computer.Shares, item)
		}
		mine = append(mine, computer)
	}
	return mine
}

// serveMine answers the page's own script. Shared pages are neighbours of this
// host, so the browser may send the cookie with their requests; the exact origin
// is what keeps them out.
func (r *Relay) serveMine(w http.ResponseWriter, request *http.Request) {
	var input mineInput
	site := r.allowSite(w, request)
	if !r.accountsOpen(request) || (site == "" && !sameOrigin(request, r.visitorScheme)) || !readBody(w, request, &input) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	action := request.PathValue("action")
	if site != "" {
		r.serveSiteAction(w, request, site, action, input)
		return
	}
	switch action {
	case "login":
		address, ok := r.loginAddress(w, connectHost, attempt{Mine: true}, url.Values{"switch": {""}})
		if !ok {
			replyError(w, http.StatusServiceUnavailable, errors.New("the sign-in service does not answer; try again later"))
			return
		}
		reply(w, http.StatusOK, map[string]string{"address": address})
		return
	case "signout":
		r.owners.signOut(w, request, r.visitorScheme == "https")
		reply(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	account, ok := r.owners.who(request)
	if !ok {
		replyError(w, http.StatusUnauthorized, errors.New("sign in first"))
		return
	}
	r.answerOwner(w, account, action, input)
}

// answerOwner does what somebody who has signed in asks.
func (r *Relay) answerOwner(w http.ResponseWriter, account, action string, input mineInput) {
	if action == "state" {
		reply(w, http.StatusOK, map[string]any{"account": account, "limit": r.config.AccountComputers, "computers": r.myComputers(account)})
		return
	}
	if action == "live" {
		reply(w, http.StatusOK, map[string]any{"now": r.config.now().UTC(), "computers": r.liveComputers(account)})
		return
	}
	link, err := r.answerMine(account, action, input)
	if err != nil {
		replyError(w, http.StatusUnprocessableEntity, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"link": link})
}

func (r *Relay) answerMine(account, action string, input mineInput) (*VisitorLink, error) {
	if owner := r.store.account(input.Node); owner == "" || owner != account {
		return nil, errNotYours
	}
	switch action {
	case "link":
		return r.linkForOwner(input.Node, input.Share)
	case "close":
		_, err := r.answerAsk(input.Node, askRequest{Do: "unlink", Share: input.Share})
		return nil, err
	case "private":
		_, err := r.answerAsk(input.Node, askRequest{Do: "unpublish", Share: input.Share})
		return nil, err
	case "remove-person":
		if !slices.ContainsFunc(r.store.visitors(input.Node, input.Share), func(v visitor) bool { return v.ID == input.Person }) {
			return nil, errNotYours
		}
		person, err := r.store.removeVisitor(input.Person)
		r.visits.cut(input.Person)
		if person.ID != "" {
			r.record(byComputer, input.Node, "visitor-removed", input.Node, input.Share, person.Name)
		}
		return nil, err
	case "remove-computer":
		_, err := r.answerAsk(input.Node, askRequest{Do: "leave"})
		return nil, err
	}
	return nil, errors.New("bad request")
}

// finishMine keeps the person signed in on this browser.
func (r *Relay) finishMine(w http.ResponseWriter, email string, verified bool, problem string, err error) {
	switch {
	case err != nil:
		r.config.Log.Warn("an owner's sign-in failed", "error", err)
		servePageState(w, http.StatusOK, "mine.html", problem)
	case !verified:
		servePageState(w, http.StatusOK, "mine.html", loginUnchecked)
	default:
		r.owners.begin(w, email, r.visitorScheme == "https")
		gateRedirect(w, minePage)
	}
}
