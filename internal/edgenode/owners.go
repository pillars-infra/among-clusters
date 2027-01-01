package edgenode

import (
	"maps"
	"time"
)

// An account is called by its email address, because operators and owners know
// it by that. Who may use it is decided by what the provider never gives to
// somebody else: its issuer and the subject there.

// ownerKept is how long an account that owns nothing is remembered. Anyone can
// open one, so they must not pile up.
const ownerKept = 24 * time.Hour

type owner struct {
	Subjects map[string]string `json:"subjects"` // by issuer, because a backup provider has names of its own
	Since    time.Time         `json:"since"`
}

// accountOf finds the account of somebody who signed in. The first person to
// sign in with an address gets its account, also where computers were connected
// before subjects were kept. Later only that person does, even after the address
// has changed at the provider.
func (s *store) accountOf(who identity) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for account, known := range s.state.Owners {
		if known.Subjects[who.issuer] == who.subject {
			return account, nil
		}
	}
	known, exists := s.state.Owners[who.email]
	if _, taken := known.Subjects[who.issuer]; taken {
		return "", errAccountTaken
	}
	previous := s.state.Owners
	owners := maps.Clone(previous)
	if owners == nil {
		owners = map[string]owner{}
	}
	maps.DeleteFunc(owners, func(account string, o owner) bool {
		return s.now().Sub(o.Since) > ownerKept && !s.state.Blocked[account] && !s.ownsLocked(account)
	})
	subjects := maps.Clone(known.Subjects)
	if subjects == nil {
		subjects = map[string]string{}
	}
	subjects[who.issuer] = who.subject
	if !exists {
		known.Since = s.now().UTC()
	}
	owners[who.email] = owner{Subjects: subjects, Since: known.Since}
	s.state.Owners = owners
	if err := writePrivate(s.path, s.state); err != nil {
		s.state.Owners = previous
		return "", err
	}
	return who.email, nil
}

func (s *store) ownsLocked(account string) bool {
	for _, node := range s.state.Nodes {
		if node.Account == account {
			return true
		}
	}
	for _, invite := range s.state.Invites {
		if invite.Account == account {
			return true
		}
	}
	return false
}
