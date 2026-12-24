package edgenode

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	fabricResource = "/apis/networking.advfab.org/v1/networkpathassessments"
	peerResource   = "/apis/peering.re8ch.com/v1/peers"
	linkResource   = "/apis/peering.re8ch.com/v1/authenticatedlinks"
	edgeResource   = "/apis/networking.re8ch.com/v1/publicedges"
)

// fakeCluster serves lists by path, all in a version that is not the preferred one. "403" and "404" answer with that code.
func fakeCluster(t *testing.T, lists map[string]string) *Watcher {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if request.Method == http.MethodPatch {
			raw, _ := io.ReadAll(request.Body)
			lists[request.URL.Path] = string(raw)
			return
		}
		if group := strings.TrimPrefix(request.URL.Path, "/apis/"); !strings.Contains(group, "/") {
			_, _ = io.WriteString(w, `{"preferredVersion":{"groupVersion":"`+group+`/v2"},"versions":[{"groupVersion":"`+group+`/v2"},{"groupVersion":"`+group+`/v1"}]}`)
			return
		}
		switch body := lists[request.URL.Path]; body {
		case "403":
			w.WriteHeader(http.StatusForbidden)
		case "", "404":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, body)
		}
	}))
	t.Cleanup(server.Close)
	return &Watcher{url: server.URL, client: server.Client(), token: func() (string, error) { return "secret", nil },
		now: func() time.Time { return time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC) }}
}

func TestNetworkViewNeverCallsMissingEvidenceHealthy(t *testing.T) {
	k := fakeCluster(t, map[string]string{
		fabricResource: `{"items":[
{"spec":{"subjectRef":{"kind":"Node","name":"good"}},"status":{"validUntil":"2026-12-24T20:04:00Z","conditions":[{"type":"EvidenceReady","status":"True","reason":"PathEvidenceReady"}]}},
{"spec":{"subjectRef":{"kind":"Node","name":"old"}},"status":{"validUntil":"2026-12-24T19:59:00Z","conditions":[{"type":"EvidenceReady","status":"True","reason":"PathEvidenceReady"}]}},
{"spec":{"subjectRef":{"kind":"Service","namespace":"shop","name":"web"}},"status":{"conditions":[{"type":"EvidenceReady","status":"False","reason":"RequiredEvidenceUnavailable"}]}},
{"spec":{"subjectRef":{"kind":"Node","name":"new"}}}]}`,
		peerResource: `{"items":[
{"metadata":{"name":"p1","namespace":"a"},"spec":{"remoteIdentityRef":"artc"},"status":{"state":"Ready","localBundleConfirmed":true,"remoteBundleConfirmed":true}},
{"metadata":{"name":"p2","namespace":"a"},"spec":{"remoteIdentityRef":"atlantic"},"status":{"state":"Ready","localBundleConfirmed":true,"remoteBundleConfirmed":true}},
{"metadata":{"name":"p3","namespace":"a"},"spec":{"remoteIdentityRef":"sijie"},"status":{"state":"Ready","localBundleConfirmed":true,"remoteBundleConfirmed":true}},
{"metadata":{"name":"p4","namespace":"a"},"spec":{"remoteIdentityRef":"half"},"status":{"state":"Ready","localBundleConfirmed":true}},
{"metadata":{"name":"p5","namespace":"a"},"spec":{"remoteIdentityRef":"paused","suspended":true},"status":{"state":"Ready","localBundleConfirmed":true,"remoteBundleConfirmed":true}},
{"metadata":{"name":"p6","namespace":"a"},"spec":{"remoteIdentityRef":"quiet"},"status":{"state":"Ready","localBundleConfirmed":true,"remoteBundleConfirmed":true}},
{"metadata":{"name":"p1","namespace":"b"},"spec":{"remoteIdentityRef":"twice"},"status":{"state":"Pending","localBundleConfirmed":true,"remoteBundleConfirmed":true}},
{"metadata":{"name":"p2","namespace":"b"},"spec":{"remoteIdentityRef":"twice","suspended":true}}]}`,
		linkResource: `{"items":[
{"metadata":{"name":"l1","namespace":"a"},"spec":{"peerRef":"p1"},"status":{"state":"Ready","latencyMillis":29,"lastObservedAt":"2026-12-24T19:59:00Z"}},
{"metadata":{"name":"l3","namespace":"a"},"spec":{"peerRef":"p3"},"status":{"state":"Connecting"}},
{"metadata":{"name":"l2","namespace":"b"},"spec":{"peerRef":"p2"},"status":{"state":"Ready","lastObservedAt":"2026-12-24T19:59:00Z"}},
{"metadata":{"name":"l6","namespace":"a"},"spec":{"peerRef":"p6"},"status":{"state":"Ready","lastObservedAt":"2026-12-24T18:00:00Z"}}]}`,
		edgeResource: `{"items":[
{"metadata":{"name":"la"},"spec":{"region":"us","enabled":true},"status":{"observedAt":"2026-12-24T19:59:30Z","services":{"a":{"ready":true},"b":{"ready":false}},"backendConditions":[{"type":"ServiceBackendReady","status":"True","reason":"Fine"}]}},
{"metadata":{"name":"cn"},"spec":{"enabled":true},"status":{"observedAt":"2026-12-24T19:59:30Z","conditions":[{"type":"Ready","status":"False","reason":"Closed"}],"backendConditions":[{"type":"ServiceBackendReady","status":"True","reason":"Fine"}]}},
{"metadata":{"name":"stale"},"spec":{"enabled":true},"status":{"observedAt":"2026-12-24T19:00:00Z","backendConditions":[{"type":"ServiceBackendReady","status":"True"}]}},
{"metadata":{"name":"off"},"spec":{"enabled":false},"status":{}}]}`,
	})
	view := k.look(context.Background())
	for name, check := range map[string]struct{ got, want []NetworkItem }{
		"paths": {view.Paths.Items, []NetworkItem{{Name: "new", State: "unknown", Detail: "NoEvidence"}, {Name: "old", State: "unknown", Detail: "EvidenceExpired"},
			{Name: "shop/web", State: "unknown", Detail: "RequiredEvidenceUnavailable"}, {Name: "good", State: "ok", Detail: "PathEvidenceReady"}}},
		"trust": {view.Trust.Items, []NetworkItem{{Name: "b/p1", State: "problem", Detail: "Pending"}, {Name: "half", State: "problem", Detail: "NotConfirmed"}, {Name: "sijie", State: "problem", Detail: "NotConnected"},
			{Name: "atlantic", State: "unknown", Detail: "NoConnectionEvidence"}, {Name: "quiet", State: "unknown", Detail: "NoConnectionEvidence"},
			{Name: "artc", State: "ok", Detail: "Connected", Millis: 29}, {Name: "b/p2", State: "off", Detail: "Suspended"}, {Name: "paused", State: "off", Detail: "Suspended"}}},
		"edges": {view.Edges.Items, []NetworkItem{{Name: "cn", State: "problem", Detail: "Closed"}, {Name: "stale", State: "unknown", Detail: "EvidenceExpired"},
			{Name: "us la", State: "ok", Detail: "Fine", Ready: 1, Total: 2}, {Name: "off", State: "off", Detail: "Disabled"}}},
	} {
		if !reflect.DeepEqual(check.got, check.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, check.got, check.want)
		}
	}
}

func TestNetworkViewTellsWhatCouldNotBeRead(t *testing.T) {
	lists := map[string]string{fabricResource: "404", peerResource: "403", edgeResource: "not json"}
	k := fakeCluster(t, lists)
	view := k.look(context.Background())
	if view.Paths.State != "absent" || view.Trust.State != "forbidden" || view.Edges.State != "failed" {
		t.Fatalf("%+v", view)
	}
	if err := k.save(context.Background(), "ns", "view", view); err != nil {
		t.Fatal(err)
	}
	var saved struct{ Data map[string]string }
	var back NetworkView
	if json.Unmarshal([]byte(lists["/api/v1/namespaces/ns/configmaps/view"]), &saved) != nil || json.Unmarshal([]byte(saved.Data[networkKey]), &back) != nil || !reflect.DeepEqual(back, view) {
		t.Fatalf("%+v", saved)
	}
	k.token = func() (string, error) { return "old", nil }
	if view = k.look(context.Background()); view.Trust.State != "failed" || k.save(context.Background(), "ns", "view", view) == nil {
		t.Fatalf("a refused sign-in went unnoticed: %+v", view)
	}
}

func TestOnlyChosenComputersSeeTheNetwork(t *testing.T) {
	n, _, _ := startPages(t)
	file := filepath.Join(t.TempDir(), networkKey)
	n.relay.config.NetworkFile = file
	node, _ := n.sharedPage(http.NotFoundHandler())
	ctx := context.Background()
	write := func(at time.Time) {
		raw, _ := json.Marshal(NetworkView{At: at, Trust: NetworkPart{State: "read", Items: []NetworkItem{{Name: "partner", State: "ok"}}}})
		if err := os.WriteFile(file, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(time.Now())
	if _, err := node.Network(ctx); err == nil || err.Error() != errNetworkOff.Error() {
		t.Fatal("a computer saw the network without permission", err)
	}
	if err := n.relay.AllowPublic("alice", true); err != nil {
		t.Fatal(err)
	}
	if _, err := node.Network(ctx); err == nil {
		t.Fatal("permission to publish also showed the network")
	}
	operate := func(action, name string) error {
		_, err := n.relay.operate("operator", action, AdminRequest{Node: name})
		return err
	}
	if operate("allow-network", "nobody") == nil {
		t.Fatal("allowed a computer that does not exist")
	}
	if err := operate("allow-network", "alice"); err != nil {
		t.Fatal(err)
	}
	if view, err := node.Network(ctx); err != nil || len(view.Trust.Items) != 1 {
		t.Fatal(view, err)
	}
	eventually(t, "the menu's permission", func() bool { view, _ := node.View(); return view.Status.MayLook })
	write(time.Now().Add(-freshFor - time.Minute))
	if _, err := node.Network(ctx); err == nil || err.Error() != errNetworkGone.Error() {
		t.Fatal("an old state was shown as current", err)
	}
	write(time.Now())
	if err := operate("disallow-network", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := node.Network(ctx); err == nil {
		t.Fatal("permission was not taken back")
	}
}
