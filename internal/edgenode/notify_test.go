package edgenode

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestNotificationsReachChatOnceAndRetry(t *testing.T) {
	n, _, gate := startPages(t)
	n.stop()
	received := make(chan notice, 20)
	var mu sync.Mutex
	refusals := 1
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if refusals > 0 {
			refusals--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var item notice
		raw, _ := io.ReadAll(r.Body)
		if json.Unmarshal(raw, &item) != nil {
			t.Error("not JSON", string(raw))
		}
		received <- item
	}))
	t.Cleanup(chat.Close)
	n.config.NotifyURL, n.config.NotifyLanguage = chat.URL+"/secret-path", "zh"
	n.start()
	next := func(action string) notice {
		t.Helper()
		select {
		case item := <-received:
			if item.Event.Action != action || !strings.HasSuffix(item.Text, "\nhttp://localhost:8445") {
				t.Fatal(item)
			}
			return item
		case <-time.After(10 * time.Second):
			t.Fatal("no notification for ", action)
			panic("unreachable")
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case item := <-received:
			t.Fatal("unexpected", item)
		case <-time.After(1200 * time.Millisecond): // longer than one reconcile
		}
	}
	node, target := n.sharedPage(http.NotFoundHandler())
	if text := next("share-requested").Text; !strings.Contains(text, "alice 请求分享 web（"+target+"）") {
		t.Fatal(text)
	}
	// Stopping and asking again for the same thing is not news.
	if err := node.Unshare("web"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "owner stop", func() bool { return n.shareState("alice", "web") == "withdrawn-by-owner" })
	if _, err := node.Share("web", target, false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "share again", func() bool { return n.shareState("alice", "web") == "approved" })
	quiet() // and a fresh one-hour approval is not reported as ending

	visitor, secret, _ := n.visitor(gate, "<!channel>")
	visitor.state("/.pillars/open", secret)
	newBrowser(t, gate, visitor.origin).state("/.pillars/open", secret)
	if text := next("link-refused").Text; !strings.Contains(text, "&lt;!channel&gt;") || strings.Contains(text, secret) {
		t.Fatal(text)
	}

	n.clock.advance(50 * time.Minute)
	next("approval-ending")
	quiet()
	if _, err := n.relay.Approve("alice", "web", target, AccessPeople, 0, time.Hour); err != nil {
		t.Fatal(err)
	}
	n.clock.advance(50 * time.Minute)
	next("approval-ending") // extended, so it ends a second time
}

func TestBrokenChatNeitherBlocksNorLeaks(t *testing.T) {
	n := startNetwork(t)
	n.stop()
	log := &safeBuffer{}
	n.config.Log = slog.New(slog.NewTextHandler(log, nil))
	n.config.NotifyURL = "http://127.0.0.1:1/hooks/TOPSECRET"
	n.start()
	n.relay.notify.retry = time.Millisecond
	for i := range 200 {
		n.relay.record(byOperator, "x", "link-refused", "alice", "web", strings.Repeat("x", i))
	}
	node := n.join("alice")
	n.run(node)
	address := n.approved(node, "alice", echoServer(t))
	if err := echo(address, []byte("still works")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the failure in the log", func() bool { return strings.Contains(log.String(), "cannot send a notification") })
	if strings.Contains(log.String(), "TOPSECRET") {
		t.Fatal("the address was logged")
	}
	for _, bad := range []string{"TOPSECRET", "ftp://TOPSECRET", "https://%zz.TOPSECRET"} {
		if _, err := newNotifier(bad, "", "", nil); err == nil || strings.Contains(err.Error(), "TOPSECRET") {
			t.Error(bad, err)
		}
	}
	for ttl, lead := range map[time.Duration]time.Duration{time.Hour: 15 * time.Minute, 24 * time.Hour: 6 * time.Hour, 30 * 24 * time.Hour: 24 * time.Hour} {
		if remindLead(ttl) != lead {
			t.Error(ttl, remindLead(ttl))
		}
	}
}
