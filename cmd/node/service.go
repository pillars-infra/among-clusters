package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

// The background service belongs to the user who turns it on. It needs no
// administrator rights; only root gets a service of the whole machine.

const (
	unitName  = "among-node.service"
	agentName = "org.amocls.among-node"
)

type serviceState struct {
	On      bool   `json:"on"`
	Running bool   `json:"running"`
	File    string `json:"file"`
	Note    string `json:"note,omitempty"`
}

// runInBackground is what the service runs. An owner who stopped or left, or a
// desktop app that took over, must not be fought by a restart, so those end
// without an error. Everything else is retried by the service manager.
func runInBackground(ctx context.Context, node *edgenode.Node) error {
	if node.Stopped() {
		return nil
	}
	err := node.Run(ctx)
	if errors.Is(err, edgenode.ErrNotJoined) || errors.Is(err, edgenode.ErrRemoved) || errors.Is(err, edgenode.ErrSuperseded) {
		node.Log.Info("the service ends", "reason", err)
		return nil
	}
	return err
}

func service(node *edgenode.Node, directory, action string) (serviceState, error) {
	if action != "on" && action != "off" && action != "status" {
		return serviceState{}, errors.New("use among-node service on, off or status")
	}
	manager, err := findManager(directory)
	if err != nil {
		return serviceState{}, err
	}
	switch action {
	case "on":
		if view, viewErr := node.View(); viewErr != nil {
			return serviceState{}, viewErr
		} else if !view.Joined {
			return serviceState{}, errors.New("this computer is not connected yet; run among-node login first")
		}
		if err = os.MkdirAll(filepath.Dir(manager.file), 0o755); err != nil {
			return serviceState{}, err
		}
		if err = os.WriteFile(manager.file, []byte(manager.content), 0o644); err != nil {
			return serviceState{}, err
		}
		if err = node.Resume(); err != nil {
			return serviceState{}, err
		}
		if err = manager.start(); err != nil {
			return serviceState{}, err
		}
	case "off":
		if !manager.installed() {
			break
		}
		if err = manager.stop(); err != nil {
			return serviceState{}, err
		}
		if err = os.Remove(manager.file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return serviceState{}, err
		}
	}
	state := serviceState{On: manager.installed(), File: manager.file}
	state.Running = state.On && manager.running()
	if state.On && manager.note != nil {
		state.Note = manager.note()
	}
	return state, nil
}

type manager struct {
	file, content string
	start, stop   func() error
	running       func() bool
	note          func() string
}

func (m manager) installed() bool { _, err := os.Stat(m.file); return err == nil }

func command(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func findManager(directory string) (manager, error) {
	program, err := os.Executable()
	if err != nil {
		return manager{}, err
	}
	if program, err = filepath.EvalSymlinks(program); err != nil {
		return manager{}, err
	}
	if strings.ContainsAny(program+directory, "\n\r") {
		return manager{}, errors.New("the program's folder has a name that a service cannot use")
	}
	switch runtime.GOOS {
	case "linux":
		return systemd(program, directory)
	case "darwin":
		return launchd(program, directory)
	}
	return manager{}, errors.New("the background service is for Linux and macOS; on Windows use the Pillars app, which can open at sign-in")
}

func systemd(program, directory string) (manager, error) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return manager{}, errors.New("this system has no systemd; let its own service manager run: " + program + " up --background")
	}
	root := os.Geteuid() == 0
	file, scope, target := "/etc/systemd/system/"+unitName, []string{}, "multi-user.target"
	if !root {
		base, err := os.UserConfigDir()
		if err != nil {
			return manager{}, err
		}
		file, scope, target = filepath.Join(base, "systemd", "user", unitName), []string{"--user"}, "default.target"
	}
	control := func(args ...string) error { return command("systemctl", append(scope, args...)...) }
	return manager{
		file:    file,
		content: unitFile(program, directory, target),
		start: func() error {
			if err := control("daemon-reload"); err != nil {
				return err
			}
			if err := control("enable", unitName); err != nil {
				return err
			}
			if !root { // otherwise a user's services end when they sign out; note tells if this was refused
				_ = command("loginctl", "enable-linger")
			}
			return control("restart", unitName) // also picks up a new program
		},
		stop:    func() error { return control("disable", "--now", unitName) },
		running: func() bool { return control("is-active", "--quiet", unitName) == nil },
		note: func() string {
			who, err := user.Current()
			if root || err != nil {
				return ""
			}
			if out, _ := exec.Command("loginctl", "show-user", who.Username, "--property=Linger", "--value").Output(); strings.TrimSpace(string(out)) == "yes" {
				return ""
			}
			return "it runs only while you are signed in; to keep it running, an administrator can run: sudo loginctl enable-linger " + who.Username
		},
	}, nil
}

// systemdQuote writes a value so that systemd reads back exactly the same one.
func systemdQuote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(value) + `"`
}

func unitFile(program, directory, target string) string {
	return `[Unit]
Description=Pillars: keeps this computer connected and shares only what its owner names
Wants=network-online.target
After=network-online.target

[Service]
Environment=` + systemdQuote("AMONG_NODE_HOME="+directory) + `
ExecStart=` + strings.ReplaceAll(systemdQuote(program), "$", "$$") + ` up --background
Restart=on-failure
RestartSec=10
NoNewPrivileges=yes

[Install]
WantedBy=` + target + "\n"
}

func launchd(program, directory string) (manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return manager{}, err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	file := filepath.Join(home, "Library", "LaunchAgents", agentName+".plist")
	if os.Geteuid() == 0 {
		domain, file = "system", "/Library/LaunchDaemons/"+agentName+".plist"
	}
	running := func() bool {
		out, err := exec.Command("launchctl", "print", domain+"/"+agentName).Output()
		return err == nil && strings.Contains(string(out), "state = running")
	}
	loaded := func() bool { return exec.Command("launchctl", "print", domain+"/"+agentName).Run() == nil }
	stop := func() error {
		if !loaded() {
			return nil
		}
		return command("launchctl", "bootout", domain+"/"+agentName)
	}
	return manager{
		file:    file,
		content: agentFile(program, directory),
		start: func() error {
			if err := stop(); err != nil {
				return err
			}
			return command("launchctl", "bootstrap", domain, file)
		},
		stop:    stop,
		running: running,
	}, nil
}

func agentFile(program, directory string) string {
	text := func(value string) string {
		var out strings.Builder
		_ = xml.EscapeText(&out, []byte(value))
		return "<string>" + out.String() + "</string>"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>` + text(agentName) + `
  <key>ProgramArguments</key><array>` + text(program) + text("up") + text("--background") + `</array>
  <key>EnvironmentVariables</key><dict><key>AMONG_NODE_HOME</key>` + text(directory) + `</dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>10</integer>
</dict>
</plist>
`
}
