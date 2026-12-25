package edgenode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type elsewhere struct {
	node, account string
	err           error
}

// waiting starts a sign-in on a computer without a browser.
func (n *network) waiting(gate *httptest.Server) (*Node, DeviceCode, chan elsewhere, context.CancelFunc) {
	n.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	n.t.Cleanup(cancel)
	node, shown, ended := n.guest(gate), make(chan DeviceCode, 1), make(chan elsewhere, 1)
	go func() {
		name, account, err := node.SignInElsewhere(ctx, testNetwork, func(code DeviceCode) { shown <- code })
		ended <- elsewhere{name, account, err}
	}()
	select {
	case code := <-shown:
		return node, code, ended, cancel
	case early := <-ended:
		n.t.Fatal("no code was shown: ", early.err)
	case <-time.After(10 * time.Second):
		n.t.Fatal("no code was shown")
	}
	return nil, DeviceCode{}, nil, nil
}

func (b *browser) device(action, code string) map[string]string {
	b.t.Helper()
	_, body, _ := b.do("POST", "/.pillars/device/"+action, `{"code":"`+code+`"}`)
	answer := map[string]string{}
	_ = json.Unmarshal([]byte(body), &answer)
	return answer
}

func (e elsewhere) check(t *testing.T, want error) {
	t.Helper()
	if want == nil && e.err != nil || want != nil && (e.err == nil || !strings.Contains(e.err.Error(), want.Error())) {
		t.Fatalf("got %v, want %v", e.err, want)
	}
}

func TestAComputerWithoutAScreenConnectsWithACode(t *testing.T) {
	n, gate, idp := startAccounts(t, 2)
	idp.as("li.lei@example.com", true)
	node, code, ended, _ := n.waiting(gate)
	if len(code.Code) != 9 || code.Page != testNetwork {
		t.Fatal(code)
	}
	phone := newBrowser(t, gate, testNetwork)
	if _, _, header := phone.do("GET", "/", ""); header.Get("Location") != "/.pillars/device" {
		t.Fatal("the short address must lead to the page for codes", header)
	}
	typed := strings.ToLower(strings.ReplaceAll(code.Code, "-", " "))
	if found := phone.device("look", typed); found["state"] != "found" || found["system"] == "" {
		t.Fatal(found)
	}
	step := phone.device("login", typed)
	if step["state"] != "go" || !strings.HasPrefix(step["address"], idp.URL) {
		t.Fatal(step)
	}
	select {
	case early := <-ended:
		t.Fatal("nobody has signed in yet", early)
	case <-time.After(100 * time.Millisecond):
	}
	if last := phone.follow(step["address"], idp); !strings.HasPrefix(last, "/.pillars/callback") {
		t.Fatal(last)
	}
	result := <-ended
	result.check(t, nil)
	if view, err := node.View(); err != nil || view.Node != result.node || view.Account != "li.lei@example.com" || result.account != view.Account || len(view.Shares) != 0 {
		t.Fatal(view, err, result)
	}
	if again := phone.device("look", code.Code); again["state"] != "unknown" {
		t.Fatal("a code works once", again)
	}
}

func TestACodeAloneIsNotEnough(t *testing.T) {
	n, gate, idp := startAccounts(t, 2)
	idp.as("li.lei@example.com", true)
	_, code, ended, _ := n.waiting(gate)
	phone := newBrowser(t, gate, testNetwork)

	// Somebody who saw the code must not get the invitation.
	program := func(path, body string) (int, string) {
		status, answer, _ := phone.do("POST", path, body, "Origin", "")
		return status, answer
	}
	if status, answer := program("/.pillars/device/poll", `{"code":"`+code.Code+`","verifier":"guess"}`); status != 403 || !strings.Contains(answer, "expired") {
		t.Fatal(status, answer)
	}
	// Another site cannot skip the page that says what is about to happen.
	for _, action := range []string{"look", "login"} {
		if status, _, header := phone.do("POST", "/.pillars/device/"+action, `{"code":"`+code.Code+`"}`, "Origin", "https://evil.example"); status != 400 || header.Get("Set-Cookie") != "" {
			t.Fatal(action, status)
		}
	}
	for _, wrong := range []string{"", "BCDF", "BCDF-GHJK", strings.Repeat("B", 5000)} {
		if found := phone.device("login", wrong); found["state"] != "unknown" {
			t.Fatal(wrong[:min(9, len(wrong))], found)
		}
	}
	// The answer of the provider belongs to the browser that asked for it.
	step := phone.device("login", code.Code)
	newBrowser(t, gate, testNetwork).follow(step["address"], idp)
	select {
	case early := <-ended:
		t.Fatal("another browser finished the sign-in", early)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCodesEnd(t *testing.T) {
	n, gate, idp := startAccounts(t, 1)
	idp.as("li.lei@example.com", false)
	_, code, ended, _ := n.waiting(gate)
	phone := newBrowser(t, gate, testNetwork)
	phone.follow(phone.device("login", code.Code)["address"], idp)
	(<-ended).check(t, errUnverified)

	_, _, ended, cancel := n.waiting(gate)
	cancel()
	(<-ended).check(t, ErrSignInCancelled)

	// The limit on computers holds here too, and the program hears why.
	idp.as("li.lei@example.com", true)
	for _, want := range []error{nil, errAccountLimit} {
		_, code, ended, _ = n.waiting(gate)
		phone.follow(phone.device("login", code.Code)["address"], idp)
		(<-ended).check(t, want)
	}
}

func TestCodesNeedAnOpenNetwork(t *testing.T) {
	n, gate, _ := startAccounts(t, 0)
	_, _, err := n.guest(gate).SignInElsewhere(context.Background(), testNetwork, func(DeviceCode) { t.Error("showed a code") })
	if err == nil || errors.Is(err, errDeviceGone) {
		t.Fatal(err)
	}
	if status, _, _ := newBrowser(t, gate, testNetwork).do("GET", "/.pillars/device", ""); status != 404 {
		t.Fatal(status)
	}
}

func TestDeviceCodes(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		code := newDeviceCode()
		if len(code) != deviceCodeSize || cleanDeviceCode(strings.ToLower(code[:4])+" - "+code[4:]) != code || seen[code] {
			t.Fatal(code)
		}
		seen[code] = true
	}
}
