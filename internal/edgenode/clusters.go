package edgenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// A look at the owner's own Kubernetes clusters, for people who run Pillars
// products there: Advanced Fabric's evidence, AmongClusters' trust and
// PublicEdge's entrances. It only reads, with the owner's own kubectl and
// permissions, and nothing of it goes to the network this computer joined.

const (
	clusterTimeout = 20 * time.Second
	freshFor       = 5 * time.Minute
)

// ClusterItem is one thing in a cluster and what is known about it now.
type ClusterItem struct {
	Name string `json:"name"`
	// State is ok, problem, off (its owner turned it off) or unknown. Missing and
	// old evidence is always unknown.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"` // the product's own word for it
	Millis int    `json:"millis,omitempty"`
	Ready  int    `json:"ready,omitempty"` // of Total services
	Total  int    `json:"total,omitempty"`
}

// ClusterPart is what one product says. State is read, absent (the product is not
// installed), forbidden or failed.
type ClusterPart struct {
	State string        `json:"state"`
	Items []ClusterItem `json:"items,omitempty"`
}

type ClusterView struct {
	Context string      `json:"context"`
	At      time.Time   `json:"at"`
	Network ClusterPart `json:"network"` // Advanced Fabric
	Trust   ClusterPart `json:"trust"`   // AmongClusters
	Edges   ClusterPart `json:"edges"`   // PublicEdge
}

var ErrNoKubectl = errors.New("kubectl was not found on this computer")

type kubectl struct {
	path string
	now  func() time.Time
}

// openKubectl also looks where a desktop app's short PATH does not reach.
func openKubectl() (kubectl, error) {
	name := "kubectl"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	home, _ := os.UserHomeDir()
	if path, err := exec.LookPath(name); err == nil {
		return kubectl{path, time.Now}, nil
	}
	for _, folder := range []string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".local/bin"), filepath.Join(home, "bin"), filepath.Join(home, ".rd/bin"), filepath.Join(home, ".docker/bin")} {
		path := filepath.Join(folder, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return kubectl{path, time.Now}, nil
		}
	}
	return kubectl{}, ErrNoKubectl
}

func (k kubectl) run(ctx context.Context, args ...string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, clusterTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, k.path, args...)
	// Sign-in helpers named in a kubeconfig usually live next to kubectl.
	command.Env = append(os.Environ(), "PATH="+os.Getenv("PATH")+string(os.PathListSeparator)+filepath.Dir(k.path))
	command.WaitDelay = time.Second
	var out, problem bytes.Buffer
	command.Stdout, command.Stderr = &out, &problem
	err := command.Run()
	return out.Bytes(), problem.String(), err
}

// ClusterContexts names the clusters in the owner's kubeconfig. It contacts none.
func ClusterContexts(ctx context.Context) ([]string, error) {
	k, err := openKubectl()
	if err != nil {
		return nil, err
	}
	return k.contexts(ctx)
}

func (k kubectl) contexts(ctx context.Context) ([]string, error) {
	out, _, err := k.run(ctx, "config", "get-contexts", "-o", "name")
	if err != nil {
		return nil, errors.New("kubectl cannot read this computer's cluster settings")
	}
	return strings.Fields(string(out)), nil
}

// LookAtCluster reads the three products in one cluster.
func LookAtCluster(ctx context.Context, name string) (ClusterView, error) {
	k, err := openKubectl()
	if err != nil {
		return ClusterView{}, err
	}
	return k.look(ctx, name)
}

func (k kubectl) look(ctx context.Context, name string) (ClusterView, error) {
	names, err := k.contexts(ctx)
	if err != nil {
		return ClusterView{}, err
	}
	if !slices.Contains(names, name) {
		return ClusterView{}, errors.New("this cluster is no longer in this computer's cluster settings")
	}
	view := ClusterView{Context: name, At: k.now().UTC().Truncate(time.Second)}
	var links ClusterPart
	var peers, linked []clusterObject
	var wait sync.WaitGroup
	for _, part := range []struct {
		resource string
		read     func([]clusterObject) []ClusterItem
		into     *ClusterPart
	}{
		{"networkpathassessments.networking.advfab.org", k.evidence, &view.Network},
		{"publicedges.networking.re8ch.com", k.edges, &view.Edges},
		{"peers.peering.re8ch.com", func(items []clusterObject) []ClusterItem { peers = items; return nil }, &view.Trust},
		{"authenticatedlinks.peering.re8ch.com", func(items []clusterObject) []ClusterItem { linked = items; return nil }, &links},
	} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			items, state := k.list(ctx, name, part.resource)
			*part.into = ClusterPart{State: state}
			if state == "read" {
				part.into.Items = part.read(items)
			}
		}()
	}
	wait.Wait()
	view.Trust.Items = k.peers(peers, linked)
	if view.Network.State == "failed" && view.Trust.State == "failed" && view.Edges.State == "failed" {
		return ClusterView{}, errors.New("this cluster does not answer, or its sign-in has ended")
	}
	return view, nil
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

func (k kubectl) list(ctx context.Context, name, resource string) ([]clusterObject, string) {
	out, problem, err := k.run(ctx, "--context="+name, "--request-timeout=15s", "get", resource, "--all-namespaces", "-o", "json")
	var answer struct{ Items []clusterObject }
	switch {
	case err == nil && json.Unmarshal(out, &answer) == nil:
		return answer.Items, "read"
	case strings.Contains(problem, "the server doesn't have a resource type"), strings.Contains(problem, "could not find the requested resource"):
		return nil, "absent"
	case strings.Contains(problem, "(Forbidden)"):
		return nil, "forbidden"
	}
	return nil, "failed"
}

func (k kubectl) fresh(at time.Time) bool { return !at.IsZero() && k.now().Sub(at) < freshFor }

func (k kubectl) evidence(items []clusterObject) []ClusterItem {
	list := []ClusterItem{}
	for _, item := range items {
		subject := item.Spec.SubjectRef
		entry := ClusterItem{Name: subject.Name, State: "unknown", Detail: "NoEvidence"}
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
		if entry.State == "ok" && !k.now().Before(item.Status.ValidUntil) {
			entry.State, entry.Detail = "unknown", "EvidenceExpired"
		}
		list = append(list, entry)
	}
	return sorted(list)
}

// peers says who this cluster trusts. Both owners confirming each other comes
// first; whether the two are connected now is separate evidence.
func (k kubectl) peers(items, links []clusterObject) []ClusterItem {
	list := []ClusterItem{}
	for _, item := range items {
		entry := ClusterItem{Name: item.Spec.RemoteIdentityRef, State: "unknown", Detail: "NoConnectionEvidence"}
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
				case k.fresh(link.Status.LastObservedAt):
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

func (k kubectl) edges(items []clusterObject) []ClusterItem {
	list := []ClusterItem{}
	for _, item := range items {
		entry := ClusterItem{Name: item.Metadata.Name, State: "unknown", Detail: "NoEvidence", Total: len(item.Status.Services)}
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
		case !k.fresh(item.Status.ObservedAt):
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
func sorted(items []ClusterItem) []ClusterItem {
	order := []string{"problem", "unknown", "ok", "off"}
	slices.SortFunc(items, func(a, b ClusterItem) int {
		if d := slices.Index(order, a.State) - slices.Index(order, b.State); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return items
}
