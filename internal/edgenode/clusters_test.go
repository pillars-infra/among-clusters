package edgenode

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

// fakeKubectl answers from files named after the resource, or fails with a file
// named after it plus ".err".
func fakeKubectl(t *testing.T, files map[string]string) kubectl {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	folder := t.TempDir()
	files["kubectl"] = `#!/bin/sh
echo "$@" >> "$0.log"
case "$1" in config) printf 'home\n-odd\n'; exit;; esac
[ "$1" = --context=home ] && [ "$3" = get ] || exit 9
file=$(dirname "$0")/$4
[ -f "$file" ] && exec cat "$file"
cat "$file.err" >&2; exit 1
`
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return kubectl{filepath.Join(folder, "kubectl"), func() time.Time { return time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC) }}
}

const (
	fabricResource = "networkpathassessments.networking.advfab.org"
	peerResource   = "peers.peering.re8ch.com"
	linkResource   = "authenticatedlinks.peering.re8ch.com"
	edgeResource   = "publicedges.networking.re8ch.com"
)

func TestClusterViewNeverCallsMissingEvidenceHealthy(t *testing.T) {
	k := fakeKubectl(t, map[string]string{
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
	view, err := k.look(context.Background(), "home")
	if err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]struct{ got, want []ClusterItem }{
		"network": {view.Network.Items, []ClusterItem{{Name: "new", State: "unknown", Detail: "NoEvidence"}, {Name: "old", State: "unknown", Detail: "EvidenceExpired"},
			{Name: "shop/web", State: "unknown", Detail: "RequiredEvidenceUnavailable"}, {Name: "good", State: "ok", Detail: "PathEvidenceReady"}}},
		"trust": {view.Trust.Items, []ClusterItem{{Name: "b/p1", State: "problem", Detail: "Pending"}, {Name: "half", State: "problem", Detail: "NotConfirmed"}, {Name: "sijie", State: "problem", Detail: "NotConnected"},
			{Name: "atlantic", State: "unknown", Detail: "NoConnectionEvidence"}, {Name: "quiet", State: "unknown", Detail: "NoConnectionEvidence"},
			{Name: "artc", State: "ok", Detail: "Connected", Millis: 29}, {Name: "b/p2", State: "off", Detail: "Suspended"}, {Name: "paused", State: "off", Detail: "Suspended"}}},
		"edges": {view.Edges.Items, []ClusterItem{{Name: "cn", State: "problem", Detail: "Closed"}, {Name: "stale", State: "unknown", Detail: "EvidenceExpired"},
			{Name: "us la", State: "ok", Detail: "Fine", Ready: 1, Total: 2}, {Name: "off", State: "off", Detail: "Disabled"}}},
	} {
		if !reflect.DeepEqual(check.got, check.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, check.got, check.want)
		}
	}
}

func TestClusterViewTellsWhatCouldNotBeRead(t *testing.T) {
	k := fakeKubectl(t, map[string]string{
		fabricResource + ".err": `error: the server doesn't have a resource type "networkpathassessments"`,
		peerResource + ".err":   `Error from server (Forbidden): peers.peering.re8ch.com is forbidden`,
		edgeResource:            `not json`,
	})
	view, err := k.look(context.Background(), "home")
	if err != nil || view.Network.State != "absent" || view.Trust.State != "forbidden" || view.Edges.State != "failed" {
		t.Fatalf("%+v %v", view, err)
	}
	if _, err = k.look(context.Background(), "--kubeconfig=/other"); err == nil {
		t.Fatal("looked at a cluster that is not in the owner's settings")
	}
	if _, err = fakeKubectl(t, map[string]string{}).look(context.Background(), "home"); err == nil {
		t.Fatal("a cluster that does not answer looked empty")
	}
	if names, err := k.contexts(context.Background()); err != nil || len(names) != 2 {
		t.Fatal(names, err)
	}
}
