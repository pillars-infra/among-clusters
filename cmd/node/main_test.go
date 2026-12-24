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
		os.Args = []string{"among-node", "app"}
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
	if state := string(ask(`{"do":"state"}`)["state"]); !strings.Contains(state, `"joined":false`) {
		t.Fatal(state)
	}
	if answer := ask(`{"do":"join","code":"nonsense"}`); answer["error"] == nil || answer["state"] == nil {
		t.Fatal("a wrong code must be refused, with the state unchanged")
	}
	for _, request := range []string{`{"do":"else"}`, "no JSON"} {
		if ask(request)["error"] == nil {
			t.Fatalf("%s must be refused", request)
		}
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
