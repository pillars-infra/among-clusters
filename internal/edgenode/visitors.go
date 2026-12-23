package edgenode

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxVisitorsPerShare = 50
	visitIdle           = 30 * time.Minute // a request after this much silence is a new visit
	watchingWindow      = time.Minute
	maxRecentRequests   = 100
)

// visitor is one named person allowed to open one approved web page. The link
// works once: the first browser that opens it is the only one it admits.
type visitor struct {
	ID          string         `json:"id"`
	Node        string         `json:"node"`
	Share       string         `json:"share"`
	Name        string         `json:"name"`
	LinkHash    []byte         `json:"linkHash,omitempty"`
	Email       string         `json:"email,omitempty"` // signs in with this address instead of a secret link
	Logins      []loginSession `json:"logins,omitempty"`
	SessionHash []byte         `json:"sessionHash,omitempty"`
	Browser     string         `json:"browser,omitempty"`
	InvitedBy   string         `json:"invitedBy"`
	InvitedAt   time.Time      `json:"invitedAt"`
	OpenedAt    *time.Time     `json:"openedAt,omitempty"`
}

func visitorsExcept(all map[string]visitor, drop func(visitor) bool) map[string]visitor {
	kept := maps.Clone(all)
	maps.DeleteFunc(kept, func(_ string, v visitor) bool { return drop(v) })
	return kept
}

func newSecret() (secret string, hash []byte) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // crypto/rand never fails on supported systems
	secret = base64.RawURLEncoding.EncodeToString(raw)
	return secret, hashSecret(secret)
}

func hashSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func sameHash(a, b []byte) bool { return len(a) > 0 && subtle.ConstantTimeCompare(a, b) == 1 }

// newVisitorHost names a page's web address. The random end keeps a browser
// from reusing what it stored for an earlier page with the same names.
func newVisitorHost(share, node string) string {
	raw := make([]byte, 5)
	_, _ = rand.Read(raw)
	suffix := strings.ToLower(base32.StdEncoding.EncodeToString(raw))
	return share[:min(len(share), 24)] + "-" + node[:min(len(node), 24)] + "-" + suffix
}

func validPersonName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || utf8.RuneCountInString(value) > 40 || !utf8.ValidString(value) {
		return "", errors.New("a person's name must have 1-40 characters")
	}
	if strings.ContainsFunc(value, func(c rune) bool { return !unicode.IsPrint(c) }) {
		return "", errors.New("a person's name must not contain control characters")
	}
	return value, nil
}

func (s *store) activePeopleGrantLocked(node, share string) (Grant, error) {
	grant, ok := s.state.Grants[grantKey(node, share)]
	if !ok || !s.now().Before(grant.ExpiresAt) || grant.Access != AccessPeople {
		return Grant{}, fmt.Errorf("%s/%s is not approved for named people", node, share)
	}
	return grant, nil
}

func (s *store) addVisitor(node, share, name, email, invitedBy string) (visitor, string, Grant, error) {
	name, err := validPersonName(name)
	if err != nil {
		return visitor{}, "", Grant{}, err
	}
	if email != "" {
		if email, err = validEmail(email); err != nil {
			return visitor{}, "", Grant{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grant, err := s.activePeopleGrantLocked(node, share)
	if err != nil {
		return visitor{}, "", Grant{}, err
	}
	count := 0
	for _, other := range s.state.Visitors {
		if other.Node == node && other.Share == share {
			count++
			if strings.EqualFold(other.Name, name) {
				return visitor{}, "", Grant{}, fmt.Errorf("%s already has a link; make a new link for them instead", other.Name)
			}
			if email != "" && other.Email == email {
				return visitor{}, "", Grant{}, fmt.Errorf("%s is already invited as %s", email, other.Name)
			}
		}
	}
	if count >= maxVisitorsPerShare {
		return visitor{}, "", Grant{}, fmt.Errorf("at most %d people can be invited to one page", maxVisitorsPerShare)
	}
	id, _ := newSecret()
	link, hash := newSecret()
	if email != "" {
		link, hash = "", nil
	}
	added := visitor{ID: id[:12], Node: node, Share: share, Name: name, Email: email, LinkHash: hash, InvitedBy: invitedBy, InvitedAt: s.now().UTC()}
	previous := s.state.Visitors
	s.state.Visitors = maps.Clone(previous)
	s.state.Visitors[added.ID] = added
	if err = writePrivate(s.path, s.state); err != nil {
		s.state.Visitors = previous
	}
	return added, link, grant, err
}

// relinkVisitor replaces a link, or signs a person with an email address out. The old link and the browser that used it stop
// working even if saving fails.
func (s *store) relinkVisitor(id string) (visitor, string, Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.state.Visitors[id]
	if !ok {
		return visitor{}, "", Grant{}, errors.New("this person is no longer on the list")
	}
	grant, err := s.activePeopleGrantLocked(current.Node, current.Share)
	if err != nil {
		return visitor{}, "", Grant{}, err
	}
	link, hash := newSecret()
	if current.Email != "" {
		link, hash = "", nil
	}
	current.Logins = nil
	current.LinkHash, current.SessionHash, current.OpenedAt, current.Browser = hash, nil, nil, ""
	s.state.Visitors[id] = current
	return current, link, grant, writePrivate(s.path, s.state)
}

func (s *store) removeVisitor(id string) (visitor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.state.Visitors[id]
	if !ok {
		return visitor{}, errors.New("this person is no longer on the list")
	}
	delete(s.state.Visitors, id)
	return current, writePrivate(s.path, s.state)
}

// findVisitor returns the visitor of an active page for whom match is true.
func (s *store) findVisitor(host string, match func(visitor) bool) (visitor, Grant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == "" {
		return visitor{}, Grant{}, false
	}
	for _, candidate := range s.state.Visitors {
		grant, err := s.activePeopleGrantLocked(candidate.Node, candidate.Share)
		if err == nil && grant.Host == host && match(candidate) {
			return candidate, grant, true
		}
	}
	return visitor{}, Grant{}, false
}

var errLinkUsed = errors.New("this link was already opened in another browser")

// openLink admits the first browser that spends the link and returns its session.
func (s *store) openLink(id string, linkHash []byte, browser string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.state.Visitors[id]
	if !ok || !sameHash(current.LinkHash, linkHash) {
		return "", errors.New("this link is no longer valid")
	}
	if len(current.SessionHash) > 0 {
		return "", errLinkUsed
	}
	previous := current
	session, hash := newSecret()
	now := s.now().UTC()
	current.SessionHash, current.OpenedAt, current.Browser = hash, &now, browser
	s.state.Visitors[id] = current
	if err := writePrivate(s.path, s.state); err != nil {
		s.state.Visitors[id] = previous
		return "", err
	}
	return session, nil
}

func (s *store) visitors(node, share string) []visitor {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []visitor{}
	for _, item := range s.state.Visitors {
		if item.Node == node && item.Share == share {
			list = append(list, item)
		}
	}
	slices.SortFunc(list, func(a, b visitor) int {
		if order := a.InvitedAt.Compare(b.InvitedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return list
}

// Request is what the console shows about one page load: no query, no contents.
type Request struct {
	At      time.Time `json:"at"`
	Visitor string    `json:"visitor"`
	Method  string    `json:"method"`
	Path    string    `json:"path"`
	Status  int       `json:"status"`
	Millis  int64     `json:"millis"`
	Bytes   int64     `json:"bytes"`
}

type visitorUse struct {
	Requests int64     `json:"requests"`
	Bytes    int64     `json:"bytes"`
	LastSeen time.Time `json:"lastSeen"`
	open     map[int]context.CancelFunc
}

// visitBook counts what each visitor used and can cut their open requests.
type visitBook struct {
	mu     sync.Mutex
	path   string
	dirty  bool
	next   int
	uses   map[string]*visitorUse
	recent map[string][]Request // by grant key, oldest first
}

func openVisitBook(directory string) *visitBook {
	book := &visitBook{path: filepath.Join(directory, "visits.json"), uses: map[string]*visitorUse{}, recent: map[string][]Request{}}
	// Counters only: if the file is missing or damaged, counting starts again.
	if readJSON(book.path, &book.uses) != nil || book.uses == nil {
		book.uses = map[string]*visitorUse{}
	}
	maps.DeleteFunc(book.uses, func(_ string, use *visitorUse) bool { return use == nil })
	return book
}

// begin reports whether this request starts a new visit. The caller must call
// end exactly once.
func (b *visitBook) begin(id string, now time.Time, cancel context.CancelFunc) (newVisit bool, end func(key string, request Request)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	use := b.uses[id]
	if use == nil {
		use = &visitorUse{}
		b.uses[id] = use
	}
	if use.open == nil {
		use.open = map[int]context.CancelFunc{}
	}
	newVisit = len(use.open) == 0 && now.Sub(use.LastSeen) > visitIdle
	b.next++
	ticket := b.next
	use.open[ticket], use.LastSeen, b.dirty = cancel, now, true
	return newVisit, func(key string, request Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(use.open, ticket)
		use.Requests++
		use.Bytes += request.Bytes
		use.LastSeen = request.At.Add(time.Duration(request.Millis) * time.Millisecond)
		b.dirty = true
		if b.uses[id] != use {
			return // removed while the request was running
		}
		list := append(b.recent[key], request)
		b.recent[key] = slices.Clone(list[max(0, len(list)-maxRecentRequests):])
	}
}

func (b *visitBook) cut(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if use := b.uses[id]; use != nil {
		for _, cancel := range use.open {
			cancel()
		}
	}
}

// keepOnly forgets people and pages that are no longer approved.
func (b *visitBook) keepOnly(visitors map[string]bool, keys map[string]Grant) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, use := range b.uses {
		if !visitors[id] {
			for _, cancel := range use.open {
				cancel()
			}
			delete(b.uses, id)
			b.dirty = true
		}
	}
	maps.DeleteFunc(b.recent, func(key string, _ []Request) bool { _, ok := keys[key]; return !ok })
}

func (b *visitBook) save() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.dirty {
		return nil
	}
	b.dirty = false
	return writePrivate(b.path, b.uses)
}

func (b *visitBook) use(id string, now time.Time) (use visitorUse, watching bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if current := b.uses[id]; current != nil {
		use = visitorUse{Requests: current.Requests, Bytes: current.Bytes, LastSeen: current.LastSeen}
		watching = len(current.open) > 0 || now.Sub(current.LastSeen) < watchingWindow
	}
	return use, watching
}

func (b *visitBook) requests(key string) []Request {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := slices.Clone(b.recent[key])
	slices.Reverse(list)
	return list
}

func (s *store) visitorIDs() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := map[string]bool{}
	for id := range s.state.Visitors {
		ids[id] = true
	}
	return ids
}

// VisitorView is what the operator sees about one person.
type VisitorView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Email     string     `json:"email,omitempty"`
	State     string     `json:"state"` // unopened, watching or away
	Browser   string     `json:"browser,omitempty"`
	InvitedBy string     `json:"invitedBy"`
	InvitedAt time.Time  `json:"invitedAt"`
	LastSeen  *time.Time `json:"lastSeen,omitempty"`
	Requests  int64      `json:"requests"`
	Bytes     int64      `json:"bytes"`
}

func (r *Relay) visitorViews(node, share string) []VisitorView {
	views := []VisitorView{}
	for _, item := range r.store.visitors(node, share) {
		use, watching := r.visits.use(item.ID, r.config.now())
		view := VisitorView{ID: item.ID, Name: item.Name, Email: item.Email, State: "away", Browser: item.Browser, InvitedBy: item.InvitedBy, InvitedAt: item.InvitedAt, Requests: use.Requests, Bytes: use.Bytes}
		if !use.LastSeen.IsZero() {
			view.LastSeen = &use.LastSeen
		}
		if item.OpenedAt == nil {
			view.State = "unopened"
		} else if watching {
			view.State = "watching"
		}
		views = append(views, view)
	}
	return views
}

// VisitorLink is shown once: the relay keeps only a hash of the link.
type VisitorLink struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email,omitempty"`
	Link      string    `json:"link"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (r *Relay) visitorLink(person visitor, secret string, grant Grant) VisitorLink {
	link := VisitorLink{ID: person.ID, Name: person.Name, Email: person.Email, Link: r.visitorAddress(grant) + "/", ExpiresAt: grant.ExpiresAt}
	if person.Email == "" {
		link.Link += strings.TrimPrefix(gatePrefix, "/") + "enter#" + secret
	}
	return link
}

func (r *Relay) InviteVisitor(actor, node, share, name, email string) (VisitorLink, error) {
	if email != "" && r.login == nil {
		return VisitorLink{}, errors.New("inviting by email is off; start the relay with --login-issuer")
	}
	person, secret, grant, err := r.store.addVisitor(node, share, name, email, actor)
	if err != nil {
		return VisitorLink{}, err
	}
	r.record(byOperator, actor, "visitor-invited", node, share, person.Name)
	return r.visitorLink(person, secret, grant), nil
}

func (r *Relay) RelinkVisitor(actor, id string) (VisitorLink, error) {
	person, secret, grant, err := r.store.relinkVisitor(id)
	r.visits.cut(id)
	if err != nil {
		return VisitorLink{}, err
	}
	action := "visitor-relinked"
	if person.Email != "" {
		action = "visitor-signed-out"
	}
	r.record(byOperator, actor, action, person.Node, person.Share, person.Name)
	return r.visitorLink(person, secret, grant), nil
}

func (r *Relay) RemoveVisitor(actor, id string) error {
	person, err := r.store.removeVisitor(id)
	r.visits.cut(id)
	if person.ID != "" {
		r.record(byOperator, actor, "visitor-removed", person.Node, person.Share, person.Name)
	}
	return err
}
