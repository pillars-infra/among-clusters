package edgenode

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// The network's own state, for the computers its operator lets see it: Advanced
// Fabric's evidence, AmongClusters' trust and PublicEdge's entrances. A computer
// asks with the identity the network gave it and needs no cluster credentials.
//
// The relay is open to the internet, so it cannot read the cluster either. A
// Watcher in a pod of its own reads the few resources and leaves a summary in a
// ConfigMap, which the relay has as a file.

const (
	freshFor     = 5 * time.Minute
	watchEvery   = time.Minute
	watchTimeout = 20 * time.Second
	maxViewItems = 100 // in each part
	networkKey   = "network.json"

	serviceAccount = "/var/run/secrets/kubernetes.io/serviceaccount"
)

var (
	errNetworkOff  = errors.New("this computer may not see the state of the network; ask the network operator")
	errNetworkGone = errors.New("the network has no current state to show; try again in a few minutes")
)

// NetworkItem is one thing in the network and what is known about it now.
type NetworkItem struct {
	Name string `json:"name"`
	// State is ok, problem, off (its owner turned it off) or unknown. Missing and
	// old evidence is always unknown.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"` // the product's own word for it
	Millis int    `json:"millis,omitempty"`
	Ready  int    `json:"ready,omitempty"` // of Total services
	Total  int    `json:"total,omitempty"`
}

// NetworkPart is what one product says. State is read, absent (the product is not
// installed), forbidden or failed.
type NetworkPart struct {
	State string        `json:"state"`
	Items []NetworkItem `json:"items,omitempty"`
	More  int           `json:"more,omitempty"` // items left out because there are too many
}

type NetworkView struct {
	At    time.Time   `json:"at"`
	Paths NetworkPart `json:"paths"` // Advanced Fabric
	Trust NetworkPart `json:"trust"` // AmongClusters
	Edges NetworkPart `json:"edges"` // PublicEdge
}

// Watcher reads one cluster with the service account of its own pod.
type Watcher struct {
	url    string
	client *http.Client
	token  func() (string, error)
	now    func() time.Time
}

func NewWatcher() (*Watcher, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	authority, err := os.ReadFile(filepath.Join(serviceAccount, "ca.crt"))
	roots := x509.NewCertPool()
	if host == "" || port == "" || err != nil || !roots.AppendCertsFromPEM(authority) {
		return nil, errors.New("watch runs only in a pod with a service account")
	}
	return &Watcher{
		url:    "https://" + net.JoinHostPort(host, port),
		client: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}},
		// The cluster replaces the token while the pod runs.
		token: func() (string, error) {
			raw, err := os.ReadFile(filepath.Join(serviceAccount, "token"))
			return strings.TrimSpace(string(raw)), err
		},
		now: time.Now,
	}, nil
}

// Run keeps the summary in a ConfigMap of the pod's namespace up to date. When it
// cannot, the summary grows old and the relay stops showing it.
func (w *Watcher) Run(ctx context.Context, configMap string, log *slog.Logger) error {
	namespace, err := os.ReadFile(filepath.Join(serviceAccount, "namespace"))
	if err != nil {
		return err
	}
	ticker := time.NewTicker(watchEvery)
	defer ticker.Stop()
	for {
		view := w.look(ctx)
		if err := w.save(ctx, strings.TrimSpace(string(namespace)), configMap, view); err != nil {
			log.Error("the summary was not saved", "error", err)
		} else {
			log.Info("saved", "paths", view.Paths.State, "trust", view.Trust.State, "edges", view.Edges.State)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (w *Watcher) save(ctx context.Context, namespace, name string, view NetworkView) error {
	raw, err := json.Marshal(view)
	if err != nil {
		return err
	}
	patch, err := json.Marshal(map[string]any{"data": map[string]string{networkKey: string(raw)}})
	if err != nil {
		return err
	}
	code, err := w.call(ctx, http.MethodPatch, "/api/v1/namespaces/"+namespace+"/configmaps/"+name, patch, nil)
	if err == nil && code != http.StatusOK {
		err = fmt.Errorf("the cluster answered %d", code)
	}
	return err
}

func (w *Watcher) call(ctx context.Context, method, path string, body []byte, into any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	token, err := w.token()
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, method, w.url+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/merge-patch+json")
	}
	response, err := w.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK && into != nil {
		err = json.NewDecoder(io.LimitReader(response.Body, 64<<20)).Decode(into)
	}
	return response.StatusCode, err
}

func (w *Watcher) look(ctx context.Context) NetworkView {
	view := NetworkView{At: w.now().UTC().Truncate(time.Second)}
	var links NetworkPart
	var peers, linked []clusterObject
	var wait sync.WaitGroup
	for _, part := range []struct {
		group, resource string
		read            func([]clusterObject) []NetworkItem
		into            *NetworkPart
	}{
		{"networking.advfab.org", "networkpathassessments", w.evidence, &view.Paths},
		{"networking.re8ch.com", "publicedges", w.edges, &view.Edges},
		{"peering.re8ch.com", "peers", func(items []clusterObject) []NetworkItem { peers = items; return nil }, &view.Trust},
		{"peering.re8ch.com", "authenticatedlinks", func(items []clusterObject) []NetworkItem { linked = items; return nil }, &links},
	} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			items, state := w.list(ctx, part.group, part.resource)
			*part.into = NetworkPart{State: state}
			if state == "read" {
				part.into.Items = part.read(items)
			}
		}()
	}
	wait.Wait()
	if view.Trust.State == "read" {
		view.Trust.Items = w.peers(peers, linked)
	}
	for _, part := range []*NetworkPart{&view.Paths, &view.Trust, &view.Edges} {
		if extra := len(part.Items) - maxViewItems; extra > 0 {
			part.Items, part.More = part.Items[:maxViewItems], extra
		}
	}
	return view
}

// clusterObject holds the few fields that are read from any of the products.
type clusterObject struct {
	Metadata struct{ Name, Namespace string }
	Spec     struct {
		// Peer and AuthenticatedLink
		RemoteIdentityRef, PeerRef string
		Suspended                  bool
		// PublicEdge
		Enabled  *bool
		Draining bool
		Region   string
		// NetworkPathAssessment
		SubjectRef struct{ Kind, Namespace, Name string }
	}
	Status struct {
		State, Reason                               string
		LocalBundleConfirmed, RemoteBundleConfirmed bool
		LatencyMillis                               int
		LastObservedAt, ObservedAt, ValidUntil      time.Time
		Conditions, BackendConditions               []struct{ Type, Status, Reason string }
		Services                                    map[string]struct{ Ready bool }
	}
}

// list looks in every version of the product's API, the preferred one first,
// because a version need not serve every resource.
func (w *Watcher) list(ctx context.Context, group, resource string) ([]clusterObject, string) {
	type version struct{ GroupVersion string }
	var about struct {
		PreferredVersion version
		Versions         []version
	}
	var answer struct{ Items []clusterObject }
	code, err := w.call(ctx, http.MethodGet, "/apis/"+group, nil, &about)
	if err == nil && code == http.StatusOK {
		code = http.StatusNotFound
		for _, version := range append([]version{about.PreferredVersion}, about.Versions...) {
			if code, err = w.call(ctx, http.MethodGet, "/apis/"+version.GroupVersion+"/"+resource, nil, &answer); err != nil || code != http.StatusNotFound {
				break
			}
		}
	}
	switch {
	case err != nil:
		return nil, "failed"
	case code == http.StatusOK:
		return answer.Items, "read"
	case code == http.StatusNotFound:
		return nil, "absent"
	case code == http.StatusForbidden:
		return nil, "forbidden"
	}
	return nil, "failed"
}

func (w *Watcher) fresh(at time.Time) bool { return !at.IsZero() && w.now().Sub(at) < freshFor }

func (w *Watcher) evidence(items []clusterObject) []NetworkItem {
	list := []NetworkItem{}
	for _, item := range items {
		subject := item.Spec.SubjectRef
		entry := NetworkItem{Name: subject.Name, State: "unknown", Detail: "NoEvidence"}
		if subject.Namespace != "" {
			entry.Name = subject.Namespace + "/" + subject.Name
		}
		for _, condition := range item.Status.Conditions {
			if condition.Type == "EvidenceReady" {
				if entry.Detail = condition.Reason; condition.Status == "True" {
					entry.State = "ok"
				}
			}
		}
		if entry.State == "ok" && !w.now().Before(item.Status.ValidUntil) {
			entry.State, entry.Detail = "unknown", "EvidenceExpired"
		}
		list = append(list, entry)
	}
	return sorted(list)
}

// peers says whom this network trusts. Both owners confirming each other comes
// first; whether the two are connected now is separate evidence.
func (w *Watcher) peers(items, links []clusterObject) []NetworkItem {
	list := []NetworkItem{}
	for _, item := range items {
		entry := NetworkItem{Name: item.Spec.RemoteIdentityRef, State: "unknown", Detail: "NoConnectionEvidence"}
		status := item.Status
		switch {
		case item.Spec.Suspended:
			entry.State, entry.Detail = "off", "Suspended"
		case !status.LocalBundleConfirmed || !status.RemoteBundleConfirmed:
			entry.State, entry.Detail = "problem", "NotConfirmed"
		case status.State != "Ready":
			entry.State, entry.Detail = "problem", status.State
		default:
			for _, link := range links {
				if link.Metadata.Namespace != item.Metadata.Namespace || link.Spec.PeerRef != item.Metadata.Name {
					continue
				}
				switch {
				case link.Status.State != "Ready":
					entry.State, entry.Detail = "problem", "NotConnected"
				case w.fresh(link.Status.LastObservedAt):
					entry.State, entry.Detail, entry.Millis = "ok", "Connected", link.Status.LatencyMillis
				}
			}
		}
		if slices.ContainsFunc(items, func(o clusterObject) bool {
			return o.Metadata != item.Metadata && o.Spec.RemoteIdentityRef == entry.Name
		}) || entry.Name == "" { // the same cluster, trusted twice
			entry.Name = item.Metadata.Namespace + "/" + item.Metadata.Name
		}
		list = append(list, entry)
	}
	return sorted(list)
}

func (w *Watcher) edges(items []clusterObject) []NetworkItem {
	list := []NetworkItem{}
	for _, item := range items {
		entry := NetworkItem{Name: item.Metadata.Name, State: "unknown", Detail: "NoEvidence", Total: len(item.Status.Services)}
		if item.Spec.Region != "" {
			entry.Name = item.Spec.Region + " " + entry.Name
		}
		for _, service := range item.Status.Services {
			if service.Ready {
				entry.Ready++
			}
		}
		conditions := append(slices.Clone(item.Status.Conditions), item.Status.BackendConditions...)
		switch {
		case item.Spec.Enabled != nil && !*item.Spec.Enabled:
			entry.State, entry.Detail = "off", "Disabled"
		case item.Spec.Draining:
			entry.State, entry.Detail = "off", "Draining"
		case !w.fresh(item.Status.ObservedAt):
			entry.Detail = "EvidenceExpired"
		default:
			for _, condition := range conditions {
				if condition.Type != "Ready" && condition.Type != "ServiceBackendReady" {
					continue
				}
				if condition.Status == "False" {
					entry.State, entry.Detail = "problem", condition.Reason
					break
				}
				if condition.Status == "True" {
					entry.State, entry.Detail = "ok", condition.Reason
				}
			}
		}
		list = append(list, entry)
	}
	return sorted(list)
}

// sorted puts what needs attention first.
func sorted(items []NetworkItem) []NetworkItem {
	order := []string{"problem", "unknown", "ok", "off"}
	slices.SortFunc(items, func(a, b NetworkItem) int {
		if d := slices.Index(order, a.State) - slices.Index(order, b.State); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return items
}

func (s *store) allowNetwork(node string, allowed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.state.Nodes[node]
	if !ok {
		return fmt.Errorf("node %q is not registered", node)
	}
	previous := record
	record.MayLook = allowed
	s.state.Nodes[node] = record
	err := writePrivate(s.path, s.state)
	if err != nil && allowed {
		s.state.Nodes[node] = previous
	}
	return err
}

func (s *store) mayLook(node string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Nodes[node].MayLook
}

// networkFor shows the summary to a computer the operator chose. Anyone can
// connect a computer by signing in, so being connected is not enough.
func (r *Relay) networkFor(node string) (*NetworkView, error) {
	if r.config.NetworkFile == "" || !r.store.mayLook(node) {
		return nil, errNetworkOff
	}
	raw, err := os.ReadFile(r.config.NetworkFile)
	var view NetworkView
	if err != nil || json.Unmarshal(raw, &view) != nil || r.config.now().Sub(view.At) > freshFor {
		return nil, errNetworkGone
	}
	return &view, nil
}

// Network asks for the state of the network this computer joined.
func (n *Node) Network(ctx context.Context) (NetworkView, error) {
	member, err := n.membership()
	if err != nil {
		return NetworkView{}, err
	}
	response, err := ask(ctx, member, askRequest{Do: "network"})
	if err == nil && response.Network == nil {
		err = errNetworkGone
	}
	if err != nil {
		return NetworkView{}, err
	}
	return *response.Network, nil
}
