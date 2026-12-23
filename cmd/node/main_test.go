package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The desktop app starts this program and talks to it over a pipe.
func TestAppModeAnswersAndEndsWithTheApp(t *testing.T) {
	if os.Getenv("AMONG_NODE_TEST_MAIN") == "1" {
		os.Args = []string{"among-node", "panel", "--app"}
		main()
		os.Exit(0)
	}
	home := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^TestAppModeAnswersAndEndsWithTheApp$")
	child.Env = append(os.Environ(), "AMONG_NODE_TEST_MAIN=1", "HOME="+home, "XDG_CONFIG_HOME="+home, "AppData="+home)
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	timer := time.AfterFunc(20*time.Second, func() { child.Process.Kill() })
	defer timer.Stop()
	lines := bufio.NewReader(out)
	ask := func(request string) map[string]json.RawMessage {
		t.Helper()
		if _, err := io.WriteString(in, request+"\n"); err != nil {
			t.Fatal(err)
		}
		line, err := lines.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var answer map[string]json.RawMessage
		if err = json.Unmarshal(line, &answer); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		return answer
	}
	first, second := string(ask("link")["link"]), string(ask("link")["link"])
	if !strings.HasPrefix(first, `"http://localhost:`) || first == second {
		t.Fatalf("each link must be new: %s", first)
	}
	if state := string(ask("status")["status"]); !strings.Contains(state, `"joined":false`) {
		t.Fatal(state)
	}
	if ask("else")["error"] == nil {
		t.Fatal("an unknown request must be refused")
	}
	in.Close()
	go func() { ended <- child.Wait() }()
	select {
	case err = <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the program outlived the app")
	}
}
