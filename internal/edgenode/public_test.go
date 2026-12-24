package edgenode

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPublicPageNeedsPermissionShowsANoticeAndEnds(t *testing.T) {
	n, _, gate := startPages(t)
	named := make(chan string, 20)
	node, _ := n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		named <- strings.Join(r.Header.Values(visitorHeader), ",") + "|" + r.Header.Get("Cookie")
		_, _ = io.WriteString(w, "the page")
	}))
	ctx := context.Background()
	friend, secret, _ := n.visitor(gate, "Li Lei")
	if friend.state("/.pillars/open", secret) != "open" {
		t.Fatal("the friend cannot open the page")
	}
	if _, err := node.Publish(ctx, "web", time.Hour); err == nil || err.Error() != errPublicOff.Error() {
		t.Fatal("published without the operator's permission")
	}
	if _, err := node.Link(ctx, "web"); err == nil {
		t.Fatal("an invited computer made a link without permission")
	}
	if err := n.relay.AllowPublic("alice", true); err != nil {
		t.Fatal(err)
	}
	if err := n.relay.AllowPublic("nobody", true); err == nil {
		t.Fatal("allowed a computer that does not exist")
	}
	if _, err := node.Publish(ctx, "web", maxPublicTTL+time.Hour); err == nil {
		t.Fatal("published for too long")
	}
	if _, err := node.Publish(ctx, "other", time.Hour); err == nil {
		t.Fatal("published something that is not shared")
	}
	public, err := node.Publish(ctx, "web", 30*time.Minute)
	if err != nil || public.Address != friend.origin+"/" {
		t.Fatal(public, err)
	}

	stranger := newBrowser(t, gate, friend.origin)
	for _, headers := range [][]string{{"Accept", "text/html"}, {"Accept", "TEXT/HTML"}, {"Sec-Fetch-Mode", "navigate"}} {
		if status, body, _ := stranger.do("GET", "/", "", headers...); status != http.StatusForbidden || strings.Contains(body, "the page") {
			t.Fatal("no notice", headers, status, body)
		}
	}
	if status, _, _ := stranger.do("POST", "/", "x", "Accept", "text/html"); status != http.StatusForbidden {
		t.Fatal("a form skipped the notice", status)
	}
	if status, body, _ := stranger.do("GET", "/api", ""); status != http.StatusOK || body != "the page" {
		t.Fatal("a program cannot use the address", status, body)
	}
	if got := <-named; got != "|" {
		t.Fatal("an unnamed visitor got a name", got)
	}
	if _, body, _ := stranger.do("GET", "/.pillars/state", ""); !strings.Contains(body, `"notice"`) {
		t.Fatal(body)
	}
	if status, _, _ := stranger.do("POST", "/.pillars/seen", "{}", "Origin", "http://other.localhost:8447"); status != http.StatusBadRequest {
		t.Fatal("another page dismissed the notice", status)
	}
	if status, _, _ := stranger.do("POST", "/.pillars/seen", "{}"); status != http.StatusOK {
		t.Fatal(status)
	}
	if status, _, _ := stranger.do("GET", "/.pillars/report", ""); status != http.StatusOK {
		t.Fatal("no page to report from", status)
	}
	for _, bad := range []string{"{}", `{"reason":"<b>my own words</b>"}`} {
		if status, _, _ := stranger.do("POST", "/.pillars/report", bad); status != http.StatusBadRequest {
			t.Fatal("accepted a report without a known reason", status)
		}
	}
	if status, body, _ := stranger.do("POST", "/.pillars/report", `{"reason":"deceives"}`); status != http.StatusOK || !strings.Contains(body, "reported") {
		t.Fatal("cannot report", status, body)
	}
	if last := n.relay.activity.newest(1)[0]; last.Action != "page-reported" || last.Node != "alice" || last.Share != "web" || last.Detail != "deceives" {
		t.Fatalf("%+v", last)
	}
	opens := func(b *browser) bool {
		status, body, _ := b.do("GET", "/", "", "Accept", "text/html")
		return status == http.StatusOK && body == "the page"
	}
	if !opens(stranger) || !opens(friend) {
		t.Fatal("the public page does not open")
	}
	if got := <-named; got != "|" {
		t.Fatal("the program saw the relay's cookie", got)
	}
	if status, _, _ := stranger.do("POST", "/", "x", "Origin", "http://other.localhost:8447"); status != http.StatusForbidden {
		t.Fatal("another site may act through a visitor", status)
	}
	eventually(t, "the owner's view", func() bool {
		view, _ := node.View()
		return view.Status.MayPublish && len(view.Status.Shares) == 1 && view.Status.Shares[0].Public != nil && view.Status.Shares[0].Public.Watching
	})

	// Closing it keeps the people with a link.
	if err = node.Unpublish(ctx, "web"); err != nil || opens(stranger) || !opens(friend) {
		t.Fatal("unpublish", err)
	}
	if status, _, _ := stranger.do("POST", "/.pillars/report", `{"reason":"other"}`); status != http.StatusNotFound {
		t.Fatal("reported a page that is not public", status)
	}
	if _, err = node.Publish(ctx, "web", 30*time.Minute); err != nil || !opens(stranger) {
		t.Fatal(err)
	}
	n.stop()
	n.start()
	eventually(t, "the page after a restart", func() bool { return opens(stranger) })
	if err = n.relay.AllowPublic("alice", false); err != nil || opens(stranger) || !opens(friend) {
		t.Fatal("taking the permission back", err)
	}
	if err = n.relay.AllowPublic("alice", true); err != nil || opens(stranger) {
		t.Fatal("permission alone opened the page", err)
	}
	if _, err = node.Publish(ctx, "web", 30*time.Minute); err != nil || !opens(stranger) {
		t.Fatal(err)
	}
	n.clock.advance(31 * time.Minute)
	if opens(stranger) || !opens(friend) {
		t.Fatal("the page did not end by itself")
	}
}

func TestPublicPageCutsRequestsWhenItCloses(t *testing.T) {
	n, _, gate := startPages(t)
	node, _ := n.sharedPage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "start")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	if err := n.relay.AllowPublic("alice", true); err != nil {
		t.Fatal(err)
	}
	public, err := node.Publish(context.Background(), "web", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{DialContext: dialTo(gate.Listener.Addr().String())}}
	defer client.CloseIdleConnections()
	var open []*http.Response
	for range maxPublicRequests {
		response, err := client.Get(public.Address)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatal(response, err)
		}
		defer response.Body.Close()
		open = append(open, response)
	}
	response, err := client.Get(public.Address)
	if err != nil || response.StatusCode != http.StatusTooManyRequests {
		t.Fatal(response, err)
	}
	response.Body.Close()
	if err = node.Unpublish(context.Background(), "web"); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _, _ = io.ReadAll(open[0].Body); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("a request outlived the public page")
	}
}
