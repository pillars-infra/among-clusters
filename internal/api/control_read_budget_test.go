package api

import (
	"context"
	"github.com/re8ch/among-clusters/internal/model"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"testing"
	"time"
)

func controlObject(kind, name string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "peering.re8ch.com/v1alpha1", "kind": kind, "metadata": map[string]any{"name": name, "namespace": "tenant"}, "spec": spec}}
}
func TestSnapshotReusesPolicyAndPeerReadsOnlyWithinOneRequest(t *testing.T) {
	identity := controlObject("ClusterIdentity", "owner", map[string]any{"trustDomain": "owner.example"})
	peer := controlObject("Peer", "consumer", map[string]any{"localIdentityRef": "owner", "remoteIdentityRef": "other"})
	policy := controlObject("PeerPolicy", "apps", map[string]any{"peerSelector": map[string]any{"matchNames": []any{"consumer"}}, "serviceClasses": []any{"app"}, "protocols": []any{"http"}, "directions": []any{"export"}})
	policyGVR := schema.GroupVersionResource{Group: "peering.re8ch.com", Version: "v1alpha1", Resource: "peerpolicies"}
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{advertisementsGVR: "ServiceAdvertisementList", importsGVR: "ImportedServiceList"}, identity, peer, policy)
	store := &KubernetesSovereignStore{Dynamic: client}
	services := []model.AdvertisedService{}
	for _, name := range []string{"a", "b", "c"} {
		services = append(services, model.AdvertisedService{Name: name, Namespace: "apps", ServiceClass: "app", Protocol: "http", Port: 8080, TargetPeers: []string{"consumer"}, TTLSeconds: 60, PolicyRef: "apps", Generation: 1})
	}
	if err := store.SyncAdvertisements(context.Background(), "tenant", "owner", services, time.Now()); err != nil {
		t.Fatal(err)
	}
	reads := map[string]int{}
	for _, a := range client.Actions() {
		if a.GetVerb() == "get" {
			reads[a.GetResource().Resource]++
		}
	}
	if reads["peerpolicies"] != 1 || reads["peers"] != 1 {
		t.Fatalf("repeated shared reads: %v", reads)
	}
	policy.Object["spec"].(map[string]any)["directions"] = []any{"import"}
	if _, err := client.Resource(policyGVR).Namespace("tenant").Update(context.Background(), policy, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncAdvertisements(context.Background(), "tenant", "owner", services, time.Now()); err == nil {
		t.Fatal("request cache retained revoked export permission")
	}
}
func TestGrantPollingReadsSharedAdvertisementOnceAndRefreshesNextPoll(t *testing.T) {
	ad := controlObject("ServiceAdvertisement", "api", map[string]any{"publisherRef": "owner", "protocol": "kubernetes-api"})
	a := controlObject("ManagedAccessGrant", "a", map[string]any{"approved": true, "advertisementRef": "api", "expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	b := a.DeepCopy()
	b.SetName("b")
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{grantsGVR: "ManagedAccessGrantList"}, ad, a, b)
	store := &KubernetesSovereignStore{Dynamic: client}
	grants, err := store.PendingGrants(context.Background(), "tenant", "owner", time.Now())
	if err != nil || len(grants) != 2 {
		t.Fatalf("grants=%v err=%v", grants, err)
	}
	reads := 0
	for _, a := range client.Actions() {
		if a.GetVerb() == "get" && a.GetResource() == advertisementsGVR {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("advertisement reads=%d", reads)
	}
	ad.Object["spec"].(map[string]any)["publisherRef"] = "other"
	if _, err = client.Resource(advertisementsGVR).Namespace("tenant").Update(context.Background(), ad, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	grants, err = store.PendingGrants(context.Background(), "tenant", "owner", time.Now())
	if err != nil || len(grants) != 0 {
		t.Fatalf("stale publisher cached across polls: %v %v", grants, err)
	}
}
