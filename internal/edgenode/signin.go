package edgenode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// DefaultNetwork is where "among-node login" signs in unless told otherwise.
const DefaultNetwork = "https://login.pages.amocls.org:8449"

// SignInLimit is how long a person may take in the browser.
const SignInLimit = 10 * time.Minute

var ErrSignInCancelled = errors.New("the sign-in was cancelled")

func networkAddress(value string) (string, error) {
	if value == "" {
		value = os.Getenv("AMONG_NODE_NETWORK")
	}
	if value == "" {
		value = DefaultNetwork
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.User != nil ||
		(parsed.Scheme != "https" && (parsed.Scheme != "http" || !strings.HasSuffix(parsed.Hostname(), "localhost"))) {
		return "", errors.New("the network's sign-in address must look like https://login.share.example.com")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// SignIn connects this computer with an account instead of an invitation code.
// open shows an address in the owner's browser, which returns to a port that
// listens on this computer only while the sign-in lasts.
func (n *Node) SignIn(ctx context.Context, network string, open func(string) error) (node, account string, err error) {
	if network, err = networkAddress(network); err != nil {
		return "", "", err
	}
	if existing, joinedErr := n.membership(); joinedErr == nil {
		return "", "", fmt.Errorf("this computer already joined as %q; run leave first", existing.Node)
	}
	ctx, cancel := context.WithTimeout(ctx, SignInLimit)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	verifier := oauth2.GenerateVerifier()
	challenge := sha256.Sum256([]byte(verifier))
	state, _ := newSecret()
	_, port, _ := net.SplitHostPort(listener.Addr().String())

	type result struct {
		node, account string
		err           error
	}
	came, finished := make(chan url.Values), make(chan result, 1)
	server := pageServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		query := request.URL.Query()
		if request.Method != http.MethodGet || request.URL.Path != "/" || request.Host != "127.0.0.1:"+port || !sameHash(hashSecret(query.Get("state")), hashSecret(state)) {
			http.NotFound(w, request)
			return
		}
		select {
		case came <- query:
			outcome := <-finished
			finished <- outcome // for the caller
			serveSignInResult(w, outcome.err)
		case <-ctx.Done():
			http.NotFound(w, request)
		}
	}))
	go func() { _ = server.Serve(listener) }()
	defer func() {
		// Lets the browser receive its page before the port closes.
		closing, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		_ = server.Shutdown(closing)
		server.Close()
	}()

	address := network + gatePrefix + "connect?" + url.Values{"challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "state": {state}, "port": {port}, "system": {runtime.GOOS}}.Encode()
	if err = open(address); err != nil {
		return "", "", fmt.Errorf("cannot open the browser: %w", err)
	}
	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", "", errors.New("the sign-in took too long; try again")
		}
		return "", "", ErrSignInCancelled
	case query := <-came:
		outcome := result{}
		outcome.node, outcome.account, outcome.err = n.finishSignIn(ctx, network, query, verifier)
		finished <- outcome
		return outcome.node, outcome.account, outcome.err
	}
}

func (n *Node) finishSignIn(ctx context.Context, network string, query url.Values, verifier string) (string, string, error) {
	switch {
	case query.Get("error") == loginUnchecked:
		return "", "", errUnverified
	case query.Get("error") == loginTaken:
		return "", "", errAccountTaken
	case query.Get("code") == "":
		return "", "", errors.New("the sign-in did not finish; try again")
	}
	answer, _, err := n.askNetwork(ctx, network, "connect", map[string]string{"code": query.Get("code"), "verifier": verifier})
	if err != nil {
		return "", "", err
	}
	return n.useInvitation(ctx, answer)
}

// networkAnswer is what the network says to a program that is signing in.
type networkAnswer struct {
	Invitation, Account, Error string
	Code, Page                 string // for a sign-in on another device
	Seconds                    int
	Waiting                    bool
}

var errUnreachable = errors.New("cannot reach the network")

func (n *Node) askNetwork(ctx context.Context, network, path string, question any) (answer networkAnswer, status int, err error) {
	raw, _ := json.Marshal(question)
	limited, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(limited, http.MethodPost, network+gatePrefix+path, bytes.NewReader(raw))
	if err != nil {
		return answer, 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := n.web.Do(request)
	if err != nil {
		return answer, 0, fmt.Errorf("%w: %w", errUnreachable, err)
	}
	defer response.Body.Close()
	if err = json.NewDecoder(io.LimitReader(response.Body, maxMessage)).Decode(&answer); err != nil {
		return answer, response.StatusCode, errors.New("the network gave an unreadable answer; try again later")
	}
	if response.StatusCode != http.StatusOK {
		return answer, response.StatusCode, errors.New(clipLine(answer.Error))
	}
	return answer, response.StatusCode, nil
}

// DeviceCode is what a person enters in a browser on any device.
type DeviceCode struct {
	Code, Page string
	Lasts      time.Duration
}

// SignInElsewhere connects a computer that has no browser of its own: show
// receives a code and the address where its owner enters it.
func (n *Node) SignInElsewhere(ctx context.Context, network string, show func(DeviceCode)) (node, account string, err error) {
	if network, err = networkAddress(network); err != nil {
		return "", "", err
	}
	if existing, joinedErr := n.membership(); joinedErr == nil {
		return "", "", fmt.Errorf("this computer already joined as %q; run leave first", existing.Node)
	}
	verifier, challenge := deviceVerifier()
	started, status, err := n.askNetwork(ctx, network, "device", map[string]string{"challenge": challenge, "system": runtime.GOOS})
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return "", "", errors.New("this network does not offer codes yet; run among-node login on a computer with a browser")
	}
	if err != nil {
		return "", "", err
	}
	// Shown in a terminal, so nothing but a code and the network's own address gets there.
	code, lasts := cleanDeviceCode(started.Code), time.Duration(started.Seconds)*time.Second
	if len(code) != deviceCodeSize || started.Page != network || lasts <= 0 || lasts > time.Hour {
		return "", "", errors.New("the network gave an unreadable answer; try again later")
	}
	show(DeviceCode{Code: code[:4] + "-" + code[4:], Page: network, Lasts: lasts})
	ctx, cancel := context.WithTimeout(ctx, lasts)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", "", errDeviceGone
			}
			return "", "", ErrSignInCancelled
		case <-time.After(n.devicePoll):
		}
		answer, _, askErr := n.askNetwork(ctx, network, "device/poll", map[string]string{"code": code, "verifier": verifier})
		switch {
		case errors.Is(askErr, errUnreachable): // the owner is still busy, so a short outage does no harm
		case askErr != nil:
			return "", "", askErr
		case !answer.Waiting:
			return n.useInvitation(ctx, answer)
		}
	}
}

func (n *Node) useInvitation(ctx context.Context, answer networkAnswer) (string, string, error) {
	if answer.Invitation == "" {
		return "", "", errors.New("the network gave an unreadable answer; try again later")
	}
	node, err := n.Join(ctx, answer.Invitation)
	if err != nil {
		return "", "", err
	}
	member, err := n.membership()
	if err == nil && !n.editMembership(member, func(current *membership) { current.Account = answer.Account }) {
		err = errors.New("cannot save the account")
	}
	return node, answer.Account, err
}

func clipLine(value string) string {
	if value == "" {
		return "the network refused the sign-in"
	}
	return strings.Map(func(c rune) rune {
		if c < ' ' {
			return ' '
		}
		return c
	}, value[:min(len(value), 200)])
}

var signInPage = template.Must(template.New("").Parse(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Pillars</title>
<style>:root{color-scheme:light dark}body{font:17px/1.6 system-ui,sans-serif;max-width:32em;margin:18vh auto;padding:0 1.5em}h1{font-size:1.5em;margin:0 0 .4em}p{margin:.2em 0}</style>
{{if .}}<h1>没有接入 · Not connected</h1><p>请关闭这个页面，回到 App 重试。</p><p>Close this page and try again in Pillars.</p><p><small>{{.}}</small></p>
{{else}}<h1>已接入 · Connected</h1><p>可以关闭这个页面了。在你选出服务之前，不会分享任何东西。</p><p>You can close this page. Nothing is shared until you pick a service.</p>{{end}}`))

func serveSignInResult(w http.ResponseWriter, problem error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "close")
	text := ""
	if problem != nil {
		text = problem.Error()
	}
	_ = signInPage.Execute(w, text)
}

// OpenBrowser shows an address in the owner's usual browser.
func OpenBrowser(link string) error {
	name, args := "xdg-open", []string{link}
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", link}
	}
	return exec.Command(name, args...).Run()
}

// Link opens a share for one more person and returns their personal link.
func (n *Node) Link(ctx context.Context, share string) (VisitorLink, error) {
	member, err := n.membership()
	if err != nil {
		return VisitorLink{}, err
	}
	response, err := ask(ctx, member, askRequest{Do: "link", Share: share})
	if err == nil && response.Link == nil {
		err = errors.New("the network sent no link")
	}
	if err != nil {
		return VisitorLink{}, err
	}
	return *response.Link, nil
}

// Unlink takes back every link to a share. The share itself stays.
func (n *Node) Unlink(ctx context.Context, share string) error {
	member, err := n.membership()
	if err == nil {
		_, err = ask(ctx, member, askRequest{Do: "unlink", Share: share})
	}
	return err
}

// ask puts one question to the relay, apart from any running connection.
func ask(ctx context.Context, member membership, request askRequest) (askResponse, error) {
	config, err := clientTLS(member.Authority, askALPN)
	if err != nil {
		return askResponse{}, err
	}
	leaf, err := parseCertificatePEM(member.CertificatePEM)
	if err != nil {
		return askResponse{}, err
	}
	config.Certificates = []tls.Certificate{{Certificate: [][]byte{leaf.Raw}, PrivateKey: member.PrivateKey}}
	var failures []error
	for _, endpoint := range directFirst(append(slices.Clone(member.Endpoints), member.Learned...)) {
		var response askResponse
		if err = exchange(ctx, endpoint, config, request, &response); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", endpoint, err))
			continue
		}
		if response.Error != "" {
			return response, errors.New(response.Error)
		}
		return response, nil
	}
	return askResponse{}, fmt.Errorf("cannot reach the network: %w", errors.Join(failures...))
}
