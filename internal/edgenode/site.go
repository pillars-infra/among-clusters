package edgenode

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A website can show owners what "My Pillars" shows them. It is only files: it
// knows no accounts, and every visitor says which network is theirs. This relay
// signs them in with its own provider, as always, and the website never sees what
// the provider says. The provider needs to know this relay only, not the website.
//
// The website holds a session in the page, not a cookie, so the browser never
// sends it along by itself. The operator names the websites that may ask.

const mineSite = minePage + "/site"

// checkSites accepts full addresses of pages, such as https://pilrs.org/my/.
func checkSites(sites []string) error {
	for _, site := range sites {
		parsed, err := url.Parse(site)
		if err != nil || parsed.Host == "" || parsed.Path == "" || parsed.User != nil || strings.ContainsAny(site, "?#*") || site != parsed.String() || parsed.Host != strings.ToLower(parsed.Host) ||
			(parsed.Scheme != "https" && (parsed.Scheme != "http" || parsed.Hostname() != "localhost")) {
			return errors.New("a website must be the full address of its page, such as https://example.com/my/")
		}
	}
	return nil
}

// siteOrigin is what a browser calls the website in its requests; empty for none.
func siteOrigin(site string) string {
	if site == "" {
		return ""
	}
	parsed, _ := url.Parse(site)
	return parsed.Scheme + "://" + strings.TrimSuffix(parsed.Host, map[string]string{"https": ":443", "http": ":80"}[parsed.Scheme])
}

// allowSite returns the website a request comes from if the operator named it,
// and lets the browser hand it the answer.
func (r *Relay) allowSite(w http.ResponseWriter, request *http.Request) string {
	w.Header().Add("Vary", "Origin")
	origin := request.Header.Get("Origin")
	if origin == "" || !r.accountsOpen(request) || !slices.ContainsFunc(r.config.Sites, func(site string) bool { return siteOrigin(site) == origin }) {
		return ""
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	return origin
}

func (r *Relay) serveSitePreflight(w http.ResponseWriter, request *http.Request) {
	if r.allowSite(w, request) == "" {
		http.NotFound(w, request)
		return
	}
	w.Header().Set("Access-Control-Allow-Methods", "POST")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// serveAbout tells any website whether it may send people here, so that it can
// say what is missing instead of failing later. It tells nothing about people.
func (r *Relay) serveAbout(w http.ResponseWriter, request *http.Request) {
	if !r.accountsOpen(request) {
		http.NotFound(w, request)
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	reply(w, http.StatusOK, map[string]any{"pillars": 1, "site": slices.Contains(r.config.Sites, request.URL.Query().Get("site")), "provider": r.login.config.Issuer, "providerSignOut": r.login.signOutPage()})
}

// serveSiteCode swaps the code for a session that only this website can use.
func (r *Relay) serveSiteCode(w http.ResponseWriter, request *http.Request) {
	origin := r.allowSite(w, request)
	site := request.URL.Query().Get("site")
	if origin == "" || !slices.Contains(r.config.Sites, site) {
		replyError(w, http.StatusForbidden, errors.New("bad request"))
		return
	}
	if granted, ok := r.takeConnect(w, request, connectRequest{Site: site}); ok {
		session, expires := r.owners.beginSite(granted.account, origin)
		reply(w, http.StatusOK, map[string]any{"session": session, "expiresAt": expires})
	}
}

func (r *Relay) serveSiteAction(w http.ResponseWriter, request *http.Request, origin, action string, input mineInput) {
	session, _ := strings.CutPrefix(request.Header.Get("Authorization"), "Bearer ")
	account, ok := r.owners.whoSite(session, origin)
	switch {
	case !ok:
		replyError(w, http.StatusUnauthorized, errors.New("sign in first"))
	case action == "signout":
		r.owners.endSite(session)
		reply(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		r.answerOwner(w, account, action, input)
	}
}

func (s *signins) beginSite(name, site string) (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	session, hash := newSecret()
	expires := s.now().Add(signinSessionLifetime)
	s.sessions[string(hash)] = signin{name: name, expires: expires, site: site}
	return session, expires
}

func (s *signins) whoSite(session, site string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	item, ok := s.sessions[string(hashSecret(session))]
	return item.name, ok && item.site == site
}

func (s *signins) endSite(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, string(hashSecret(session)))
}
