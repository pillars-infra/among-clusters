package edgenode

import (
	"bytes"
	"embed"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// The pages are plain files without a build step or outside resources, so they
// work in a network that has no internet access.
//
//go:embed web
var webFiles embed.FS

const pagePolicy = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func pageHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Security-Policy", pagePolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Robots-Tag", "noindex")
}

func servePage(w http.ResponseWriter, status int, name string) { servePageState(w, status, name, "") }

// servePageState also tells the page's script why it is shown. state is always
// one of this package's own words.
func servePageState(w http.ResponseWriter, status int, name, state string) {
	content, err := webFiles.ReadFile("web/" + name)
	if err != nil {
		http.Error(w, "page missing", http.StatusInternalServerError)
		return
	}
	content = bytes.Replace(content, []byte(`data-state=""`), []byte(`data-state="`+state+`"`), 1)
	pageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(content)
}

// assetHandler serves only the named files, so one page's code is not offered
// by another.
func assetHandler(prefix string, names ...string) http.Handler {
	types := map[string]string{".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8"}
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		name := strings.TrimPrefix(request.URL.Path, prefix)
		content, err := webFiles.ReadFile("web/" + name)
		if err != nil || !slices.Contains(names, name) {
			http.NotFound(w, request)
			return
		}
		pageHeaders(w)
		w.Header().Set("Content-Type", types[path.Ext(name)])
		_, _ = w.Write(content)
	})
}

func reply(w http.ResponseWriter, status int, value any) {
	pageHeaders(w)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = writeMessage(w, value)
}

func replyError(w http.ResponseWriter, status int, err error) {
	reply(w, status, map[string]string{"error": err.Error()})
}

func readBody(w http.ResponseWriter, request *http.Request, value any) bool {
	return strings.HasPrefix(request.Header.Get("Content-Type"), "application/json") &&
		json.NewDecoder(http.MaxBytesReader(w, request.Body, maxMessage)).Decode(value) == nil
}

// pageServer has no overall write limit: a shared page may stream for hours.
func pageServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
}

const (
	signinLinkLifetime    = 10 * time.Minute
	signinSessionLifetime = 12 * time.Hour
)

type signin struct {
	name    string
	expires time.Time
	site    string // the website that holds this session; empty for a browser's cookie
}

// signins turns one-time links into browser sessions. Both live in memory, so a
// restart signs everybody out.
type signins struct {
	mu       sync.Mutex
	cookie   string
	now      func() time.Time
	links    map[string]signin // by secret hash
	sessions map[string]signin
}

func newSignins(cookie string, now func() time.Time) *signins {
	return &signins{cookie: cookie, now: now, links: map[string]signin{}, sessions: map[string]signin{}}
}

func (s *signins) pruneLocked() {
	for _, table := range []map[string]signin{s.links, s.sessions} {
		for key, item := range table {
			if !s.now().Before(item.expires) {
				delete(table, key)
			}
		}
	}
}

func (s *signins) link(name string) (secret string, expires time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	secret, hash := newSecret()
	expires = s.now().Add(signinLinkLifetime)
	s.links[string(hash)] = signin{name: name, expires: expires}
	return secret, expires
}

func (s *signins) spend(w http.ResponseWriter, secret string, secure bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	key := string(hashSecret(secret))
	item, ok := s.links[key]
	if !ok {
		return false
	}
	delete(s.links, key)
	s.beginLocked(w, item.name, secure)
	return true
}

// begin signs in somebody whose identity was checked in another way.
func (s *signins) begin(w http.ResponseWriter, name string, secure bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	s.beginLocked(w, name, secure)
}

func (s *signins) beginLocked(w http.ResponseWriter, name string, secure bool) {
	session, hash := newSecret()
	s.sessions[string(hash)] = signin{name: name, expires: s.now().Add(signinSessionLifetime)}
	s.setCookie(w, session, int(signinSessionLifetime/time.Second), secure)
}

func (s *signins) setCookie(w http.ResponseWriter, value string, maxAge int, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: s.cookie, Value: value, Path: "/", HttpOnly: true, Secure: secure,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (s *signins) who(request *http.Request) (string, bool) {
	cookie, err := request.Cookie(s.cookie)
	if err != nil {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	item, ok := s.sessions[string(hashSecret(cookie.Value))]
	return item.name, ok && item.site == ""
}

func (s *signins) signOut(w http.ResponseWriter, request *http.Request, secure bool) {
	if cookie, err := request.Cookie(s.cookie); err == nil {
		s.mu.Lock()
		delete(s.sessions, string(hashSecret(cookie.Value)))
		s.mu.Unlock()
	}
	s.setCookie(w, "", -1, secure)
}

// signedPages serves a page and its actions to signed-in browsers only. origin
// is the one address it answers to, which stops other sites from reaching it.
func signedPages(origin string, auth *signins, page string, assets []string, actions map[string]func(who string, request *http.Request, w http.ResponseWriter) (any, error)) http.Handler {
	scheme, host, _ := strings.Cut(origin, "://")
	mux := http.NewServeMux()
	mux.Handle("GET /assets/", assetHandler("/assets/", assets...))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { servePage(w, http.StatusOK, page) })
	mux.HandleFunc("POST /api/signin", func(w http.ResponseWriter, request *http.Request) {
		var input struct{ Secret string }
		if !readBody(w, request, &input) || !auth.spend(w, input.Secret, scheme == "https") {
			replyError(w, http.StatusUnauthorized, errSignin)
			return
		}
		reply(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/signout", func(w http.ResponseWriter, request *http.Request) {
		auth.signOut(w, request, scheme == "https")
		reply(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/{action}", func(w http.ResponseWriter, request *http.Request) {
		who, ok := auth.who(request)
		if !ok {
			replyError(w, http.StatusUnauthorized, errSignin)
			return
		}
		action, ok := actions[request.PathValue("action")]
		if !ok {
			http.NotFound(w, request)
			return
		}
		result, err := action(who, request, w)
		if err != nil {
			replyError(w, http.StatusUnprocessableEntity, err)
			return
		}
		reply(w, http.StatusOK, result)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if !strings.EqualFold(request.Host, host) || (request.Method != http.MethodGet && !strings.EqualFold(request.Header.Get("Origin"), origin)) {
			replyError(w, http.StatusForbidden, errAddress)
			return
		}
		mux.ServeHTTP(w, request)
	})
}
