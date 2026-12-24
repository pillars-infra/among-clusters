package edgenode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// A public page can be opened by anyone who has its address. Everyone can
// connect a computer by signing in, so this could carry fake sign-in pages. That
// is why the operator allows it computer by computer, it ends by itself, and a
// browser shows a notice before the first page.

const (
	maxPublicTTL      = accountShareTTL
	maxPublicRequests = 50 // at the same time, per page
	noticeDuration    = 24 * time.Hour
)

var (
	errPublicOff = errors.New("this computer may not open pages to everyone; ask the network operator")
	errOpenedAs  = errors.New("the network operator opened this service in another way")
)

func publicVisitor(grant Grant) string { return "public:" + grantKey(grant.Node, grant.Share) }

// PublicStatus tells the owner about a page that anyone can open now.
type PublicStatus struct {
	Address  string    `json:"address"`
	Until    time.Time `json:"until"`
	Watching bool      `json:"watching"`
	Requests int64     `json:"requests"`
}

func (r *Relay) publicStatus(grant Grant) *PublicStatus {
	if !r.config.now().Before(grant.PublicUntil) {
		return nil
	}
	use, watching := r.visits.use(publicVisitor(grant), r.config.now())
	return &PublicStatus{Address: r.visitorAddress(grant) + "/", Until: grant.PublicUntil, Watching: watching, Requests: use.Requests}
}

func (s *store) mayPublish(node string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Nodes[node].MayPublish
}

// allowPublic also closes the computer's public pages when it is taken back, in
// memory even if saving fails.
func (s *store) allowPublic(node string, allowed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.state.Nodes[node]
	if !ok {
		return fmt.Errorf("node %q is not registered", node)
	}
	previous := record
	record.MayPublish = allowed
	s.state.Nodes[node] = record
	if !allowed {
		for key, grant := range s.state.Grants {
			if grant.Node == node {
				grant.PublicUntil = time.Time{}
				s.state.Grants[key] = grant
			}
		}
	}
	err := writePrivate(s.path, s.state)
	if err != nil && allowed {
		s.state.Nodes[node] = previous
	}
	return err
}

// setPublic opens an approved page to everyone until then; the zero time closes it.
func (s *store) setPublic(node, share, target string, until time.Time) (Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	grant, err := s.activePeopleGrantLocked(node, share)
	if err != nil {
		return Grant{}, err
	}
	if !until.IsZero() && (!s.state.Nodes[node].MayPublish || grant.Target != target || until.After(grant.ExpiresAt)) {
		return Grant{}, errPublicOff
	}
	key, previous := grantKey(node, share), grant
	grant.PublicUntil = until
	s.state.Grants[key] = grant
	if err = writePrivate(s.path, s.state); err != nil && !until.IsZero() {
		s.state.Grants[key] = previous
	}
	return grant, err
}

func (s *store) publicGrant(host string) (Grant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, grant := range s.state.Grants {
		if host != "" && grant.Host == host && grant.Access == AccessPeople && s.now().Before(grant.ExpiresAt) && s.now().Before(grant.PublicUntil) {
			return grant, true
		}
	}
	return Grant{}, false
}

// AllowPublic decides whether a computer's owner may open pages to everyone.
func (r *Relay) AllowPublic(node string, allowed bool) error {
	err := r.store.allowPublic(node, allowed)
	r.reconcile() // cuts requests to pages that are no longer public
	return err
}

// publishForOwner opens a page to everyone. The people who already have a link
// keep it, also after the page stops being public.
func (r *Relay) publishForOwner(node, share string, ttl time.Duration) (Grant, error) {
	if !r.store.mayPublish(node) {
		return Grant{}, errPublicOff
	}
	if err := checkTTL(ttl, maxPublicTTL); err != nil {
		return Grant{}, err
	}
	until := r.config.now().Add(ttl).UTC().Truncate(time.Second)
	grant, err := r.approveForOwner(node, share, until)
	if err == nil {
		grant, err = r.store.setPublic(node, share, grant.Target, until)
	}
	r.reconcile()
	if err == nil {
		r.record(byComputer, node, "page-public", node, share, until.Format(time.RFC3339))
	}
	return grant, err
}

func (r *Relay) unpublish(node, share string) error {
	_, err := r.store.setPublic(node, share, "", time.Time{})
	r.reconcile()
	if err == nil {
		r.record(byComputer, node, "page-private", node, share, "")
	}
	return err
}

// approveForOwner makes the owner's own request take the place of an operator's
// approval, for a web page and a week only. It keeps an approval that lasts.
func (r *Relay) approveForOwner(node, share string, until time.Time) (Grant, error) {
	target := r.offered(node, share)
	if target == "" {
		return Grant{}, fmt.Errorf("%q is not shared, or this computer is not connected", share)
	}
	grant, active := r.store.grant(node, share)
	if active && grant.access() != AccessPeople {
		return Grant{}, errOpenedAs
	}
	if active && grant.Target == target && !grant.ExpiresAt.Before(until) {
		return grant, nil
	}
	return r.Approve(node, share, target, AccessPeople, 0, accountShareTTL)
}

// offered returns the target the computer reports for a share now.
func (r *Relay) offered(node, share string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current := r.sessions[node]; current != nil {
		return current.shares[share]
	}
	return ""
}

// anyone admits a browser without a link to a page that is public now.
func (r *Relay) anyone(request *http.Request) (visitor, Grant, bool) {
	grant, ok := r.store.publicGrant(r.pageName(request))
	return visitor{ID: publicVisitor(grant), Node: grant.Node, Share: grant.Share}, grant, ok
}

func (r *Relay) noticeCookie() string {
	return strings.Replace(r.gateCookie(), "visit", "notice", 1)
}

// needsNotice is true for a request that would show a page in a browser that has
// not seen the notice. A browser says so itself, and a page cannot change that.
// Programs, such as those that call an API, are let through.
func (r *Relay) needsNotice(request *http.Request) bool {
	return r.needsNoticeCookie(request) && (request.Header.Get("Sec-Fetch-Mode") == "navigate" || strings.Contains(strings.ToLower(request.Header.Get("Accept")), "text/html"))
}

func (r *Relay) needsNoticeCookie(request *http.Request) bool {
	cookie, err := request.Cookie(r.noticeCookie())
	return err != nil || cookie.Value != "seen"
}

func (r *Relay) serveNoticeSeen(w http.ResponseWriter, request *http.Request) {
	var input struct{}
	if !sameOrigin(request, r.visitorScheme) || !readBody(w, request, &input) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	r.setGateCookie(w, r.noticeCookie(), "seen", noticeDuration)
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

// reportReasons are the only words a stranger can put into the relay's record.
var reportReasons = []string{"deceives", "illegal", "other"}

// serveReport lets anyone tell the operator about a public page. It keeps
// nothing about who reported, and does not close the page: otherwise anyone
// could close anyone's page.
func (r *Relay) serveReport(w http.ResponseWriter, request *http.Request) {
	var input struct{ Reason string }
	if !sameOrigin(request, r.visitorScheme) || !readBody(w, request, &input) || !slices.Contains(reportReasons, input.Reason) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	_, grant, ok := r.anyone(request)
	if !ok {
		replyError(w, http.StatusNotFound, errors.New("closed"))
		return
	}
	r.record(byVisitor, "someone", "page-reported", grant.Node, grant.Share, input.Reason)
	reply(w, http.StatusOK, map[string]string{"state": "reported"})
}

// Publish opens a share to everyone for a while and returns its address.
func (n *Node) Publish(ctx context.Context, share string, ttl time.Duration) (PublicStatus, error) {
	member, err := n.membership()
	if err != nil {
		return PublicStatus{}, err
	}
	response, err := ask(ctx, member, askRequest{Do: "publish", Share: share, Seconds: int64(ttl / time.Second)})
	if err == nil && response.Public == nil {
		err = errors.New("the network sent no address")
	}
	if err != nil {
		return PublicStatus{}, err
	}
	return *response.Public, nil
}

// Unpublish closes a share to everyone but the people with a link.
func (n *Node) Unpublish(ctx context.Context, share string) error {
	member, err := n.membership()
	if err == nil {
		_, err = ask(ctx, member, askRequest{Do: "unpublish", Share: share})
	}
	return err
}
