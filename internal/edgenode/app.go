package edgenode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ServeApp keeps this computer connected for a desktop app and does what the app
// asks: one line of JSON in, one line out. It opens no port. It returns when the
// app closes its end, however the app ended, so nothing stays shared unseen.
func ServeApp(ctx context.Context, node *Node, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	// The app opens the browser, because a sandboxed program may not start others.
	pages := make(chan string, 1)
	p := &Panel{node: node, life: ctx, open: func(page string) error {
		select {
		case <-pages: // from a sign-in that was started again
		default:
		}
		pages <- page
		return nil
	}}
	defer p.goodbye()
	defer cancel()
	p.resume()
	answers := json.NewEncoder(out)
	for lines := bufio.NewScanner(in); lines.Scan(); {
		var request struct {
			Do string `json:"do"`
			PanelInput
		}
		var answer struct {
			State    *PanelState  `json:"state,omitempty"`
			Services []Service    `json:"services,omitempty"`
			Link     string       `json:"link,omitempty"`
			Page     string       `json:"page,omitempty"` // for the app to open in the browser
			Network  *NetworkView `json:"network,omitempty"`
			Error    string       `json:"error,omitempty"`
		}
		err := json.Unmarshal(lines.Bytes(), &request)
		if action, known := panelActions[request.Do]; err != nil {
			err = errors.New("bad request")
		} else if known {
			limited, done := context.WithTimeout(ctx, time.Minute)
			err = action(p, limited, request.PanelInput)
			done()
			if request.Do == "signin" && err == nil {
				select {
				case answer.Page = <-pages:
				case <-time.After(5 * time.Second): // the state says what went wrong
				}
			}
		} else if request.Do == "services" {
			answer.Services = LocalServices(ctx)
		} else if request.Do == "link" {
			var link VisitorLink
			limited, done := context.WithTimeout(ctx, time.Minute)
			link, err = p.node.Link(limited, request.Name)
			done()
			answer.Link = link.Link
		} else if request.Do == "network" {
			var view NetworkView
			limited, done := context.WithTimeout(ctx, time.Minute)
			if view, err = p.node.Network(limited); err == nil {
				answer.Network = &view
			}
			done()
		} else if request.Do == "publish" {
			var public PublicStatus
			limited, done := context.WithTimeout(ctx, time.Minute)
			public, err = p.node.Publish(limited, request.Name, time.Duration(request.Hours)*time.Hour)
			done()
			answer.Link = public.Address
		} else if request.Do != "state" {
			err = errors.New("unknown request")
		}
		if state, problem := p.state(); problem == nil {
			answer.State = &state
		} else if err == nil {
			err = problem
		}
		if err != nil {
			answer.Error = err.Error()
		}
		if err = answers.Encode(answer); err != nil {
			return err
		}
	}
	return nil
}

// Service is a program of this user that accepts connections on this computer.
type Service struct {
	Port      int    `json:"port"`
	Program   string `json:"program"`
	Sensitive string `json:"sensitive,omitempty"` // what others could control
	App       bool   `json:"app,omitempty"`       // an installed app's own port, seldom meant for others
}

// riskyPrograms names programs whose port number alone does not give them away.
var riskyPrograms = []struct{ risk, names string }{
	{"a proxy that lends out this computer's internet connection", "mihomo clash verge v2ray xray sing-box surge shadowsocks ss-local privoxy tor squid"},
	{"remote control", "todesk teamviewer anydesk rustdesk sunlogin parsec"},
}

func riskOf(program string, port string) string {
	for _, group := range riskyPrograms {
		for name := range strings.FieldsSeq(group.names) {
			// A short name must match a whole word, so that "tor" is not "storybook".
			words := strings.FieldsFunc(strings.ToLower(program), func(r rune) bool { return r == ' ' || r == '.' || r == '_' })
			if slices.ContainsFunc(words, func(word string) bool { return word == name || len(name) > 4 && strings.HasPrefix(word, name) }) {
				return group.risk
			}
		}
	}
	return SensitiveService(net.JoinHostPort("127.0.0.1", port))
}

// LocalServices lists what the owner could share, so that nobody has to know a
// port number. It is empty where lsof is missing. An app from the Mac App Store
// may not see other programs, so there it asks the usual ports for a web page.
func LocalServices(ctx context.Context) []Service {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if os.Getenv("APP_SANDBOX_CONTAINER_ID") != "" { // set by macOS
		return webPages(ctx, usualPorts())
	}
	list, _ := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcn").Output() // also fails when some processes are hidden
	return parseServices(list, os.Getpid(), func(pid string) string {
		path, _ := exec.CommandContext(ctx, "ps", "-o", "comm=", "-p", pid).Output()
		return strings.TrimSpace(string(path))
	})
}

func parseServices(list []byte, self int, pathOf func(pid string) string) []Service {
	var services []Service
	var program string
	skip, app := false, false
	for line := range bytes.Lines(list) {
		kind, value := line[0], strings.TrimSpace(string(line[1:]))
		switch kind {
		case 'p':
			path := pathOf(value)
			program = filepath.Base(path)
			// Docker's port belongs to a container that the owner started.
			app = strings.Contains(path, "/Applications/") && !strings.Contains(path, "/Docker.app/")
			// The system's own services, such as AirPlay, are not the owner's to share.
			skip = value == strconv.Itoa(self) || slices.ContainsFunc([]string{"/System/", "/usr/libexec/", "/usr/sbin/", "/Library/Apple/"}, func(prefix string) bool { return strings.HasPrefix(path, prefix) })
		case 'c':
			if program == "." || program == "" {
				program = value
			}
		case 'n':
			host, text, err := net.SplitHostPort(value)
			port, _ := strconv.Atoi(text)
			// High ports are picked at random and will be different next time.
			if err != nil || skip || port <= 0 || port >= 49152 || !slices.Contains([]string{"*", "127.0.0.1", "0.0.0.0"}, host) ||
				slices.ContainsFunc(services, func(s Service) bool { return s.Port == port }) {
				continue
			}
			services = append(services, Service{port, program, riskOf(program, text), app})
		}
	}
	slices.SortFunc(services, func(a, b Service) int { return a.Port - b.Port })
	return services
}
