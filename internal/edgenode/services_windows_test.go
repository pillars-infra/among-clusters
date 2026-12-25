package edgenode

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The test starts a copy of itself, because a program never lists its own ports.
func TestWindowsFindsAProgramThatListens(t *testing.T) {
	if address := os.Getenv("TEST_LISTEN"); address != "" {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		fmt.Println("listening")
		_, _ = os.Stdin.Read(make([]byte, 1)) // until the parent closes it
		return
	}
	for _, address := range []string{"127.0.0.1:41877", ":41878"} {
		command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		command.Env = append(os.Environ(), "TEST_LISTEN="+address)
		input, _ := command.StdinPipe()
		output, _ := command.StdoutPipe()
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		if line, _ := bufio.NewReader(output).ReadString('\n'); !strings.HasPrefix(line, "listening") {
			t.Fatal(line)
		}
		_, port, _ := net.SplitHostPort(address)
		found := LocalServices(context.Background())
		if !slices.ContainsFunc(found, func(s Service) bool {
			return fmt.Sprint(s.Port) == port && strings.HasPrefix(s.Program, "edgenode") && s.Sensitive == "" && !s.App
		}) {
			t.Errorf("%s is missing: %+v", address, found)
		}
		// Port 135 is always open and belongs to Windows itself.
		if slices.ContainsFunc(found, func(s Service) bool { return s.Port == 135 || s.Port == 445 }) {
			t.Errorf("lists the system's own ports: %+v", found)
		}
		input.Close()
		_ = command.Wait()
	}
}

func TestWindowsTellsAppsFromTheOwnersPrograms(t *testing.T) {
	t.Setenv("ProgramFiles", `C:\Program Files`)
	for path, want := range map[string]bool{`c:\program files\Ollama\ollama.exe`: true, `C:\Program Files\nodejs\node.exe`: false, `C:\Program Files Other\x.exe`: false, `D:\work\server.exe`: false} {
		program := strings.TrimSuffix(strings.ToLower(path[strings.LastIndex(path, `\`)+1:]), ".exe")
		if installedApp(path, program) != want {
			t.Error(path)
		}
	}
}
