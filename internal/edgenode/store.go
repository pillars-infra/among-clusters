package edgenode

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type inviteRecord struct {
	Node      string            `json:"node"`
	TokenHash []byte            `json:"tokenHash"`
	ExpiresAt time.Time         `json:"expiresAt"`
	UsedBy    ed25519.PublicKey `json:"usedBy,omitempty"`
	Account   string            `json:"account,omitempty"`
}
type nodeRecord struct {
	PublicKey  ed25519.PublicKey `json:"publicKey"`
	EnrolledAt time.Time         `json:"enrolledAt"`
	Account    string            `json:"account,omitempty"`    // whose sign-in connected it; empty if an operator invited it
	MayPublish bool              `json:"mayPublish,omitempty"` // its owner may open pages to everyone
	MayLook    bool              `json:"mayLook,omitempty"`    // it may see the state of the network
}

// Grant is the operator's time-limited approval of one exact share target.
type Grant struct {
	Node      string    `json:"node"`
	Share     string    `json:"share"`
	Target    string    `json:"target"`
	Port      int       `json:"port,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
	RemindAt  time.Time `json:"remindAt,omitzero"`
	Access    string    `json:"access,omitempty"` // empty means AccessNetwork, as in older state files
	Host      string    `json:"host,omitempty"`   // first label of the web address, for AccessPeople
	// PublicUntil also lets everyone else open the page until then, for AccessPeople.
	PublicUntil time.Time `json:"publicUntil,omitzero"`
}

const (
	AccessNetwork = "network" // a port without a login, for programs in the network
	AccessPeople  = "people"  // a web page for named visitors only
)

func grantKey(node, share string) string { return node + "/" + share }

type relayState struct {
	TrustDomain  string                  `json:"trustDomain"`
	AuthorityDER []byte                  `json:"authorityDer"`
	AuthorityKey ed25519.PrivateKey      `json:"authorityKey"`
	Invites      map[string]inviteRecord `json:"invites"` // by node name
	Nodes        map[string]nodeRecord   `json:"nodes"`   // revoked nodes are deleted
	Grants       map[string]Grant        `json:"grants"`
	Visitors     map[string]visitor      `json:"visitors,omitempty"` // by visitor ID
	Paused       bool                    `json:"paused,omitempty"`
	Blocked      map[string]bool         `json:"blocked,omitempty"` // accounts that may not connect computers
	Owners       map[string]owner        `json:"owners,omitempty"`  // who is behind an account, by account
}

// store is the single writer of the relay's durable decisions.
type store struct {
	mu        sync.Mutex
	path      string
	state     relayState
	authority *x509.Certificate
	now       func() time.Time
}

func openStore(directory, trustDomain string, now func() time.Time) (*store, error) {
	s := &store{path: filepath.Join(directory, "relay.json"), now: now}
	err := readJSON(s.path, &s.state)
	if errors.Is(err, os.ErrNotExist) {
		der, key, createErr := newAuthority(trustDomain, now())
		if createErr != nil {
			return nil, createErr
		}
		s.state = relayState{TrustDomain: trustDomain, AuthorityDER: der, AuthorityKey: key}
		err = writePrivate(s.path, s.state)
	}
	if err != nil {
		return nil, fmt.Errorf("relay state %s: %w", s.path, err)
	}
	if s.state.TrustDomain != trustDomain {
		return nil, fmt.Errorf("relay state belongs to trust domain %q, not %q", s.state.TrustDomain, trustDomain)
	}
	if s.state.Invites == nil {
		s.state.Invites = map[string]inviteRecord{}
	}
	if s.state.Nodes == nil {
		s.state.Nodes = map[string]nodeRecord{}
	}
	if s.state.Grants == nil {
		s.state.Grants = map[string]Grant{}
	}
	if s.state.Visitors == nil {
		s.state.Visitors = map[string]visitor{}
	}
	s.authority, err = x509.ParseCertificate(s.state.AuthorityDER)
	return s, err
}

func (s *store) invite(node, account string, ttl time.Duration) (token string, expires time.Time, err error) {
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		return "", time.Time{}, err
	}
	token = base64.RawURLEncoding.EncodeToString(secret)
	hash := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.state.Nodes[node]; exists {
		return "", time.Time{}, fmt.Errorf("node %q is already connected to this network; revoke it before inviting it again", node)
	}
	expires = s.now().Add(ttl).UTC().Truncate(time.Second)
	previous, existed := s.state.Invites[node]
	s.state.Invites[node] = inviteRecord{Node: node, TokenHash: hash[:], ExpiresAt: expires, Account: account}
	if err = writePrivate(s.path, s.state); err != nil {
		if existed {
			s.state.Invites[node] = previous
		} else {
			delete(s.state.Invites, node)
		}
	}
	return token, expires, err
}

var errInvite = errors.New("the invitation is invalid, expired or already used; ask for a new one")

// enroll spends an invitation. Repeating it with the same key is allowed until
// the invitation expires, so a lost reply does not strand the computer.
func (s *store) enroll(token string, public ed25519.PublicKey) (string, []byte, error) {
	if len(public) != ed25519.PublicKeySize {
		return "", nil, errInvite
	}
	hash := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	for node, invite := range s.state.Invites {
		if subtle.ConstantTimeCompare(invite.TokenHash, hash[:]) != 1 {
			continue
		}
		if !s.now().Before(invite.ExpiresAt) || (len(invite.UsedBy) > 0 && !bytes.Equal(invite.UsedBy, public)) {
			return "", nil, errInvite
		}
		der, err := s.issueLocked(node, public)
		if err != nil {
			return "", nil, err
		}
		if len(invite.UsedBy) == 0 {
			used := invite
			used.UsedBy = public
			s.state.Invites[node] = used
			s.state.Nodes[node] = nodeRecord{PublicKey: public, EnrolledAt: s.now().UTC(), Account: invite.Account}
			if err = writePrivate(s.path, s.state); err != nil {
				s.state.Invites[node] = invite
				delete(s.state.Nodes, node)
				return "", nil, err
			}
		}
		return node, der, nil
	}
	return "", nil, errInvite
}

func (s *store) issueLocked(node string, public ed25519.PublicKey) ([]byte, error) {
	return issue(s.authority, s.state.AuthorityKey, spiffe(s.state.TrustDomain, nodePath+node), public,
		x509.ExtKeyUsageClientAuth, nodeCertificateLifetime, s.now())
}

// authorized requires the certificate key to match the current registration, so
// deleting the registration revokes every certificate issued for it.
func (s *store) authorized(node string, public ed25519.PublicKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.state.Nodes[node]
	return ok && bytes.Equal(record.PublicKey, public)
}

func (s *store) renew(node string, public ed25519.PublicKey) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, ok := s.state.Nodes[node]; !ok || !bytes.Equal(record.PublicKey, public) {
		return nil, errors.New("this computer is no longer registered")
	}
	return s.issueLocked(node, public)
}

func (s *store) putGrant(grant Grant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.state.Nodes[grant.Node]; !ok {
		return fmt.Errorf("node %q is not registered", grant.Node)
	}
	key := grantKey(grant.Node, grant.Share)
	previous, existed := s.state.Grants[key]
	visitors := s.state.Visitors
	// Renewing keeps the people on the list. Anything else starts an empty one.
	if !existed || !s.now().Before(previous.ExpiresAt) || previous.Host != grant.Host || previous.Target != grant.Target {
		s.state.Visitors = visitorsExcept(visitors, func(v visitor) bool { return grantKey(v.Node, v.Share) == key })
	}
	s.state.Grants[key] = grant
	err := writePrivate(s.path, s.state)
	if err != nil {
		s.state.Visitors = visitors
		if existed {
			s.state.Grants[key] = previous
		} else {
			delete(s.state.Grants, key)
		}
	}
	return err
}

// deleteGrant and revoke keep the in-memory removal even if saving fails: access
// stops now, and the returned error says it may come back after a restart.
func (s *store) deleteGrant(node, share string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := grantKey(node, share)
	if _, ok := s.state.Grants[key]; !ok {
		return fmt.Errorf("%s has no approval to withdraw", key)
	}
	delete(s.state.Grants, key)
	s.state.Visitors = visitorsExcept(s.state.Visitors, func(v visitor) bool { return grantKey(v.Node, v.Share) == key })
	return writePrivate(s.path, s.state)
}

func (s *store) revoke(node string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, registered := s.state.Nodes[node]
	_, invited := s.state.Invites[node]
	if !registered && !invited {
		return fmt.Errorf("node %q is not known", node)
	}
	delete(s.state.Nodes, node)
	delete(s.state.Invites, node)
	for key, grant := range s.state.Grants {
		if grant.Node == node {
			delete(s.state.Grants, key)
		}
	}
	s.state.Visitors = visitorsExcept(s.state.Visitors, func(v visitor) bool { return v.Node == node })
	return writePrivate(s.path, s.state)
}

// setPaused keeps a pause in memory even if saving it fails, because stopping
// must always work. Resuming needs the change to be saved.
func (s *store) setPaused(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state.Paused
	s.state.Paused = paused
	err := writePrivate(s.path, s.state)
	if err != nil && !paused {
		s.state.Paused = previous
	}
	return err
}

func (s *store) paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Paused
}

// InviteView is an invitation that nobody has used yet.
type InviteView struct {
	Node      string    `json:"node"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *store) openInvites() []InviteView {
	s.mu.Lock()
	defer s.mu.Unlock()
	open := []InviteView{}
	for node, invite := range s.state.Invites {
		if len(invite.UsedBy) == 0 && invite.Account == "" && s.now().Before(invite.ExpiresAt) {
			open = append(open, InviteView{Node: node, ExpiresAt: invite.ExpiresAt})
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i].Node < open[j].Node })
	return open
}

func (s *store) grant(node, share string) (Grant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	grant, ok := s.state.Grants[grantKey(node, share)]
	return grant, ok && s.now().Before(grant.ExpiresAt)
}

func (s *store) activeGrants() map[string]Grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := map[string]Grant{}
	for key, grant := range s.state.Grants {
		if s.now().Before(grant.ExpiresAt) {
			active[key] = grant
		}
	}
	return active
}

func (s *store) nodes() ([]string, map[string]nodeRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names, records := []string{}, map[string]nodeRecord{}
	for name, record := range s.state.Nodes {
		names = append(names, name)
		records[name] = record
	}
	sort.Strings(names)
	return names, records
}
