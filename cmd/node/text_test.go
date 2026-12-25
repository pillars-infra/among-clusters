package main

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

func TestEveryAnswerHasTextInBothLanguages(t *testing.T) {
	defer func(before bool) { chinese = before }(chinese)
	until := time.Now().Add(time.Hour)
	view := edgenode.LocalView{Joined: true, Node: "linux-abc", Account: "a@example.com", Down: []string{"web"},
		Shares: []edgenode.Share{{Name: "web", Target: "127.0.0.1:3000"}, {Name: "docs", Target: "127.0.0.1:4000"}},
		Status: edgenode.NodeStatus{State: "connected", Shares: []edgenode.ShareStatus{{Name: "web", State: "approved", ExpiresAt: &until, People: []edgenode.PersonStatus{{Name: "Guest 1", Watching: true}}}}}}
	values := []any{joined{true, "linux-abc", "a@example.com", ""}, sharedNow{view.Shares[0], "run among-node link web"}, versionInfo{"1"}, done{true}, view, edgenode.LocalView{},
		edgenode.VisitorLink{Link: "https://x", ExpiresAt: until}, edgenode.PublicStatus{Address: "https://x", Until: until},
		serviceState{}, serviceState{On: true}, serviceState{On: true, Running: true}, serviceState{On: true, Running: true, Note: "an administrator can run: sudo x"}}
	for _, value := range values {
		chinese = true
		zh := describe(value)
		chinese = false
		en := describe(value)
		if zh == "" || en == "" || strings.Contains(zh+en, "%!") {
			t.Errorf("%T: %q %q", value, zh, en)
		}
	}
	text := describe(view)
	for _, want := range []string{"open until", "not running", "Guest 1, viewing now", "nobody can open it yet"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
}

// Programs rely on these names.
func TestJSONNamesStay(t *testing.T) {
	for want, value := range map[string]any{
		`{"joined":true,"node":"n","next":"x"}`: joined{true, "n", "", "x"},
		`{"version":"1"}`:                       versionInfo{"1"},
		`{"ok":true}`:                           done{true},
		`{"share":{"name":"web","target":"127.0.0.1:1"},"next":"x"}`: sharedNow{edgenode.Share{Name: "web", Target: "127.0.0.1:1"}, "x"},
	} {
		if raw, err := json.Marshal(value); err != nil || string(raw) != want {
			t.Errorf("%s, want %s (%v)", raw, want, err)
		}
	}
}

func TestServiceFilesKeepOddNames(t *testing.T) {
	unit := unitFile(`/home/a b/100%/$x/among-node`, `/home/a b/"q"`, "default.target")
	for _, want := range []string{`ExecStart="/home/a b/100%%/$$x/among-node" up --background`, `Environment="AMONG_NODE_HOME=/home/a b/\"q\""`, "Restart=on-failure", "WantedBy=default.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("%s is missing in:\n%s", want, unit)
		}
	}
	agent := agentFile("/Users/a&b/<x>/among-node", "/Users/a&b")
	var texts []string
	for decoder := xml.NewDecoder(strings.NewReader(agent)); ; {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if text, ok := token.(xml.CharData); ok {
			texts = append(texts, string(text))
		}
	}
	if all := strings.Join(texts, "|"); !strings.Contains(all, "/Users/a&b/<x>/among-node") {
		t.Fatal(all)
	}
}
