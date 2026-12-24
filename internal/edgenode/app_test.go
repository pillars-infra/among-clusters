package edgenode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDesktopAppJoinsSharesAndEndsWithoutAPort(t *testing.T) {
	n, _, _ := startPages(t)
	node := OpenNode(t.TempDir())
	node.poll, node.heartbeat = 20*time.Millisecond, 200*time.Millisecond
	requests, in := io.Pipe()
	out, answers := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- ServeApp(context.Background(), node, requests, answers) }()
	lines := bufio.NewReader(out)
	ask := func(request map[string]any) (answer struct {
		State PanelState
		Page  string
		Error string
	}) {
		t.Helper()
		if err := json.NewEncoder(in).Encode(request); err != nil {
			t.Fatal(err)
		}
		line, err := lines.ReadBytes('\n')
		if err == nil {
			err = json.Unmarshal(line, &answer)
		}
		if err != nil {
			t.Fatal(err)
		}
		return answer
	}
	for range 2 { // also after the owner closed the browser
		if answer := ask(map[string]any{"do": "signin"}); !strings.HasPrefix(answer.Page, "https://") || !answer.State.SigningIn {
			t.Fatal("no page to sign in", answer)
		}
	}
	ask(map[string]any{"do": "cancel"})
	if answer := ask(map[string]any{"do": "join", "code": n.invite("alice")}); answer.Error != "" || !answer.State.Joined {
		t.Fatal(answer)
	}
	if answer := ask(map[string]any{"do": "share", "name": "web", "target": echoServer(t)}); answer.Error != "" || len(answer.State.Shares) != 1 {
		t.Fatal(answer)
	}
	eventually(t, "the request to arrive", func() bool { return n.shareState("alice", "web") == "pending" })
	if answer := ask(map[string]any{"do": "share", "name": "ssh", "target": "22"}); answer.Error == "" {
		t.Fatal("remote control must not be shared without a confirmation")
	}
	if answer := ask(map[string]any{"do": "unshare", "name": "web"}); answer.Error != "" || len(answer.State.Shares) != 0 {
		t.Fatal(answer)
	}
	ask(map[string]any{"do": "stop"})
	eventually(t, "disconnect", func() bool { return !n.relay.Nodes()[0].Online })
	ask(map[string]any{"do": "start"})
	eventually(t, "reconnect", func() bool { return n.relay.Nodes()[0].Online })
	in.Close() // the app crashed
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	eventually(t, "nothing left connected", func() bool { return !n.relay.Nodes()[0].Online })
}

func TestServicesToShareLeaveOutTheSystemAndRandomPorts(t *testing.T) {
	list := "p10\ncnode\nf20\nn*:3000\nf21\nn[::1]:3000\np11\ncControlCe\nf9\nn*:5000\np12\ncollama\nf3\nn127.0.0.1:11434\nf4\nn127.0.0.1:60123\np13\ncvnc\nn*:5900\np14\ncself\nn127.0.0.1:4000\np15\ncshort\nn192.168.1.5:80\np16\ncmihomo\nn127.0.0.1:7890\np17\ncstorybook\nn*:6006\np18\nccom.docke\nn*:8080\np19\ncToDesk\nn*:37600\n"
	paths := map[string]string{"10": "/opt/homebrew/bin/node", "11": "/System/Library/CoreServices/ControlCenter.app/Contents/MacOS/ControlCenter", "12": "/Applications/Ollama.app/Contents/Resources/ollama", "13": "", "14": "/x/among-node", "18": "/Applications/Docker.app/Contents/MacOS/com.docker.backend", "19": "/Applications/ToDesk.app/Contents/MacOS/ToDesk"}
	got := parseServices([]byte(list), 14, func(pid string) string { return paths[pid] })
	want := []Service{{3000, "node", "", false}, {5900, "vnc", SensitiveService("127.0.0.1:5900"), false}, {6006, "storybook", "", false},
		{7890, "mihomo", riskyPrograms[0].risk, false}, {8080, "com.docker.backend", "", false}, {11434, "ollama", "", true}, {37600, "ToDesk", riskyPrograms[1].risk, true}}
	if !reflect.DeepEqual(got, want) || want[1].Sensitive == "" {
		t.Fatalf("%+v", got)
	}
}
