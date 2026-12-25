package edgenode

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// A computer without a screen cannot open the browser that signs its owner in.
// Its program shows a short code instead, and the owner enters that on a phone
// or another computer (as in RFC 8628). The code only says which program is
// waiting: what the program gets also needs a secret that it never shows.
//
// Somebody could send their own code to another person, to connect a computer to
// that person's account. So a link never carries the code, and the page says
// what is about to be connected before anybody signs in.

const (
	deviceLifetime = 10 * time.Minute
	devicePoll     = 3 * time.Second
	maxDevices     = 1000
	deviceLetters  = "BCDFGHJKLMNPQRSTVWXZ" // no vowels, so no words, and nothing that looks like a digit
	deviceCodeSize = 8
)

var errDeviceGone = errors.New("the code expired; try again")

// device is a program that waits for its owner to sign in elsewhere.
type device struct {
	challenge, system string
	expires           time.Time
	account           string // set once the owner has signed in
	unverified        bool
}

func newDeviceCode() string {
	code := make([]byte, 0, deviceCodeSize)
	for raw := make([]byte, 1); len(code) < deviceCodeSize; {
		_, _ = rand.Read(raw)
		// Larger values would make the first letters more likely than the rest.
		if int(raw[0]) < 256-256%len(deviceLetters) {
			code = append(code, deviceLetters[int(raw[0])%len(deviceLetters)])
		}
	}
	return string(code)
}

// cleanDeviceCode accepts a code the way people type it.
func cleanDeviceCode(value string) string {
	return strings.Map(func(c rune) rune {
		if strings.ContainsRune(deviceLetters, c) {
			return c
		}
		return -1
	}, strings.ToUpper(value[:min(len(value), 40)]))
}

func (r *Relay) findDevice(code string) (device, bool) {
	r.connectMu.Lock()
	defer r.connectMu.Unlock()
	found, ok := r.devices[cleanDeviceCode(code)]
	return found, ok && r.config.now().Before(found.expires)
}

// serveDeviceStart gives a waiting program its code. Only programs call it.
func (r *Relay) serveDeviceStart(w http.ResponseWriter, request *http.Request) {
	var input struct{ Challenge, System string }
	if !r.accountsOpen(request) || request.Header.Get("Origin") != "" || !readBody(w, request, &input) || !connectChallenge.MatchString(input.Challenge) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	now, code := r.config.now(), newDeviceCode()
	r.connectMu.Lock()
	maps.DeleteFunc(r.devices, func(_ string, d device) bool { return !now.Before(d.expires) })
	_, taken := r.devices[code]
	full := taken || len(r.devices) >= maxDevices
	if !full {
		r.devices[code] = device{challenge: input.Challenge, system: connectSystems[input.System], expires: now.Add(deviceLifetime)}
	}
	r.connectMu.Unlock()
	if full {
		replyError(w, http.StatusServiceUnavailable, errors.New("too many computers are signing in right now; try again in a few minutes"))
		return
	}
	reply(w, http.StatusOK, map[string]any{"code": code[:4] + "-" + code[4:], "page": r.visitorScheme + "://" + loginHost + "." + r.visitorSuffix, "seconds": int(deviceLifetime / time.Second)})
}

// serveDevicePoll answers the program that knows the verifier behind the code.
func (r *Relay) serveDevicePoll(w http.ResponseWriter, request *http.Request) {
	var input struct{ Code, Verifier string }
	if !r.accountsOpen(request) || request.Header.Get("Origin") != "" || !readBody(w, request, &input) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	key, challenge := cleanDeviceCode(input.Code), sha256.Sum256([]byte(input.Verifier))
	r.connectMu.Lock()
	found, ok := r.devices[key]
	ok = ok && r.config.now().Before(found.expires) && found.challenge == base64.RawURLEncoding.EncodeToString(challenge[:])
	if ok && (found.account != "" || found.unverified) {
		delete(r.devices, key) // answered once
	}
	r.connectMu.Unlock()
	switch {
	case !ok:
		replyError(w, http.StatusForbidden, errDeviceGone)
	case found.unverified:
		replyError(w, http.StatusForbidden, errUnverified)
	case found.account == "":
		reply(w, http.StatusOK, map[string]bool{"waiting": true})
	default:
		r.replyInvitation(w, found.account, found.system)
	}
}

// serveDeviceLook tells the person what a code belongs to.
func (r *Relay) serveDeviceLook(w http.ResponseWriter, request *http.Request) {
	r.withDevice(w, request, func(_ string, found device) {
		reply(w, http.StatusOK, map[string]string{"state": "found", "system": found.system})
	})
}

// serveDeviceLogin starts the sign-in. Another site cannot call it, so nobody
// gets past the page that says what is about to happen.
func (r *Relay) serveDeviceLogin(w http.ResponseWriter, request *http.Request) {
	r.withDevice(w, request, func(code string, _ device) {
		// Always asks which account, because this browser may belong to somebody else.
		address, ok := r.loginAddress(w, connectHost, attempt{Device: code}, url.Values{"switch": {""}})
		if !ok {
			replyError(w, http.StatusServiceUnavailable, errors.New("the sign-in service does not answer; try again later"))
			return
		}
		reply(w, http.StatusOK, map[string]string{"state": "go", "address": address})
	})
}

func (r *Relay) withDevice(w http.ResponseWriter, request *http.Request, use func(code string, found device)) {
	var input struct{ Code string }
	if !r.accountsOpen(request) || !sameOrigin(request, r.visitorScheme) || !readBody(w, request, &input) {
		replyError(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	found, ok := r.findDevice(input.Code)
	if !ok || found.account != "" {
		reply(w, http.StatusOK, map[string]string{"state": "unknown"})
		return
	}
	use(cleanDeviceCode(input.Code), found)
}

// finishDevice records who signed in for the program that shows this code.
func (r *Relay) finishDevice(code, account string, verified bool) (state string) {
	r.connectMu.Lock()
	defer r.connectMu.Unlock()
	found, ok := r.devices[code]
	switch {
	case !ok || !r.config.now().Before(found.expires) || found.account != "":
		return "gone"
	case !verified:
		found.unverified, state = true, loginUnchecked
	default:
		found.account, state = account, "done"
	}
	r.devices[code] = found
	return state
}

func deviceVerifier() (verifier, challenge string) {
	verifier = oauth2.GenerateVerifier()
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}
