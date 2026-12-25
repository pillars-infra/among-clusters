package desktop

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

// fakeShell runs the menu on the test's own thread.
type fakeShell struct {
	later          chan func()
	mark           Mark
	title          string
	told           []string
	opened, copied string
	login, quit    bool
}

func (s *fakeShell) Later(do func())              { s.later <- do }
func (s *fakeShell) Show(mark Mark, title string) { s.mark, s.title = mark, title }
func (s *fakeShell) Tell(text string, _ bool)     { s.told = append(s.told, text) }
func (s *fakeShell) Open(page string) error       { s.opened = page; return nil }
func (s *fakeShell) Copy(text string) error       { s.copied = text; return nil }
func (s *fakeShell) Copied() string               { return s.copied }
func (s *fakeShell) OpensAtLogin() bool           { return s.login }
func (s *fakeShell) SetOpensAtLogin(on bool) error {
	s.login = on
	return nil
}
func (s *fakeShell) Quit() { s.quit = true }

func (s *fakeShell) next(t *testing.T) {
	t.Helper()
	select {
	case do := <-s.later:
		do()
	case <-time.After(20 * time.Second):
		t.Fatal("no answer")
	}
}

func start(t *testing.T, chinese bool) (*App, *fakeShell) {
	shell := &fakeShell{later: make(chan func(), 10)}
	app := Start(edgenode.OpenNode(t.TempDir()), shell, chinese, nil)
	t.Cleanup(app.Stop)
	if shell.mark != Connecting {
		t.Fatal("shows a state before it is known", shell.mark)
	}
	shell.next(t)
	return app, shell
}

// find follows a path of titles; each matches by its start.
func find(t *testing.T, items []Item, path ...string) Item {
	t.Helper()
	for _, item := range items {
		if strings.HasPrefix(item.Title, path[0]) {
			if len(path) == 1 {
				return item
			}
			return find(t, item.Items, path[1:]...)
		}
	}
	t.Fatalf("no %q in %s", path[0], Text(items))
	return Item{}
}

func TestANewComputerIsOfferedSignInAndSharesNothing(t *testing.T) {
	app, shell := start(t, false)
	if shell.mark != New || app.Joined() || strings.Contains(Text(app.Items()), "Share a service") {
		t.Fatal(shell.mark, Text(app.Items()))
	}
	find(t, app.Items(), "Sign in…")
	shell.copied = "hello"
	find(t, app.Items(), "Join with").Do()
	if text := Text(app.Items()); !strings.Contains(text, "Joining…") || strings.Contains(text, "Sign in…") {
		t.Fatal("offers more while it works", text)
	}
	shell.next(t)
	if len(shell.told) != 1 || shell.told[0] != "What you copied is not an invitation code" {
		t.Fatal(shell.told)
	}
	// The same after someone copied a whole book, which must not end the program.
	shell.copied = strings.Repeat("x", 1<<20)
	find(t, app.Items(), "Join with").Do()
	shell.next(t)
	if len(shell.told) != 2 || shell.told[1] != shell.told[0] {
		t.Fatal(shell.told)
	}
	find(t, app.Items(), "Open at login").Do()
	if !find(t, app.Items(), "Open at login").Checked {
		t.Fatal("open at login is not shown")
	}
	find(t, app.Items(), "Stop sharing and quit").Do()
	if !shell.quit {
		t.Fatal("did not quit")
	}
}

func TestTheMenuOfASharingComputer(t *testing.T) {
	raw, err := os.ReadFile("../../apps/macos/sample.json") // the Mac app shows the same
	if err != nil {
		t.Fatal(err)
	}
	for _, chinese := range []bool{false, true} {
		app, shell := start(t, chinese)
		if err := app.Sample([]byte("{}")); !errors.Is(err, errNoSample) {
			t.Fatal(err)
		}
		if err := app.Sample(raw); err != nil {
			t.Fatal(err)
		}
		if shell.mark != Watching {
			t.Fatal(shell.mark, shell.title)
		}
		menu := app.Items()
		if chinese {
			for _, words := range []string{"已连接，有 1 个网页对所有人公开", "demo：任何人都能打开", "访客 1", "公开给所有人", "集群信任：1 个正常，1 个有问题", "partner，29 毫秒", "公网入口：没有安装"} {
				if !strings.Contains(Text(menu), words) {
					t.Errorf("lacks %s in\n%s", words, Text(menu))
				}
			}
			if strings.Contains(Text(menu), "{}") {
				t.Error(Text(menu))
			}
			continue
		}
		find(t, menu, "demo: open to everyone", "Copy the public address").Do()
		if shell.copied != "https://demo.share.example/" {
			t.Fatal(shell.copied)
		}
		find(t, menu, "notes: nobody can open it yet", "Open to everyone", "For 1 day")
		find(t, menu, "Cloud network", "Cluster trust: 1 fine, 1 with problems", "⚠ branch: trusted, but not connected now")
		if find(t, menu, "Share a service", "node  :8080").Do == nil {
			t.Error("a harmless service needs no confirmation")
		}
		if find(t, menu, "Share a service", "⚠ vnc  :5900").Do != nil {
			t.Error("screen sharing must ask first")
		}
		find(t, menu, "Share a service", "⚠ vnc  :5900", "I understand the risk").Do()
		shell.next(t)
		if len(shell.told) != 1 { // this computer has not joined, whatever the sample says
			t.Error(shell.told)
		}
	}
}

func TestShareNames(t *testing.T) {
	for program, want := range map[string]string{"node": "node-80", "com.docker.backend": "com-docker-backend-80", "7zip": "web-80", "": "web-80", "数据": "web-80",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaa-b": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaa-80"} {
		if got := shareName(program, 80); got != want {
			t.Errorf("%s: %s", program, got)
		}
	}
}
