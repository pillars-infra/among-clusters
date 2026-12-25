// Package desktop is the Pillars menu for a computer with a notification area.
// It draws nothing itself: a Shell shows the menu that Items describes. What it
// says and allows follows apps/macos/Pillars.swift.
package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

// Mark is the state that the icon shows.
type Mark string

const (
	Connected  Mark = "connected"
	Watching   Mark = "watching"
	Connecting Mark = "connecting"
	Off        Mark = "off"
	New        Mark = "new"
	Problem    Mark = "problem"
)

var Marks = []Mark{Connected, Watching, Connecting, Off, New, Problem}

// Item is one line of the menu. Without Do and Items it only informs.
type Item struct {
	Title     string
	Do        func()
	Items     []Item
	Checked   bool
	Separator bool
}

// Shell is what the operating system provides. All calls come from its own
// thread, and it runs every Do there.
type Shell interface {
	Later(func()) // run on the shell's thread; safe to call from any other
	Show(mark Mark, title string)
	Tell(text string, problem bool) // a short notice outside the menu
	Open(page string) error
	Copy(text string) error
	Copied() string
	OpensAtLogin() bool
	SetOpensAtLogin(bool) error
	Quit()
}

type answer struct {
	State    *edgenode.PanelState  `json:"state"`
	Services []edgenode.Service    `json:"services"`
	Link     string                `json:"link"`
	Page     string                `json:"page"`
	Network  *edgenode.NetworkView `json:"network"`
	Error    string                `json:"error"`
}

// App is the menu around one connection to a network.
type App struct {
	shell   Shell
	chinese bool

	in      io.Closer
	ended   chan struct{}
	turn    sync.Mutex // one request at a time
	lines   *bufio.Reader
	encoder *json.Encoder

	// Used on the shell's thread only.
	state         *edgenode.PanelState
	services      []edgenode.Service
	network       *edgenode.NetworkView
	working, note string
	problem       string
	refreshing    bool
}

// Start connects this computer if it was connected before. ready runs once the
// state is known.
func Start(node *edgenode.Node, shell Shell, chinese bool, ready func()) *App {
	requests, in := io.Pipe()
	out, answers := io.Pipe()
	a := &App{shell: shell, chinese: chinese, in: in, ended: make(chan struct{}), lines: bufio.NewReader(out), encoder: json.NewEncoder(in)}
	go func() {
		defer close(a.ended)
		err := edgenode.ServeApp(context.Background(), node, requests, answers)
		if err == nil {
			err = io.EOF
		}
		requests.CloseWithError(err)
		answers.CloseWithError(err)
	}()
	a.draw()
	a.refresh(ready)
	return a
}

// Stop says goodbye to the network, so that nothing stays shared.
func (a *App) Stop() {
	a.in.Close()
	select {
	case <-a.ended:
	case <-time.After(5 * time.Second):
	}
}

func (a *App) t(zh, en string) string {
	if a.chinese {
		return zh
	}
	return en
}

type request map[string]any

func (a *App) ask(r request, done func(answer)) {
	go func() {
		a.turn.Lock()
		defer a.turn.Unlock()
		var result answer
		err := a.encoder.Encode(r)
		if err == nil {
			var line []byte
			if line, err = a.lines.ReadBytes('\n'); err == nil {
				err = json.Unmarshal(line, &result)
			}
		}
		if err != nil {
			result = answer{Error: err.Error()}
		}
		a.shell.Later(func() { done(result) })
	}()
}

// Refresh asks for the current state. It does nothing while something else runs.
func (a *App) Refresh() {
	if a.working == "" && !a.refreshing {
		a.refresh(nil)
	}
}

func (a *App) refresh(done func()) {
	a.refreshing = true
	a.ask(request{"do": "services"}, func(result answer) {
		a.refreshing = false
		if result.State != nil {
			a.state = result.State
		}
		a.services = result.Services
		a.draw()
		if done != nil {
			done()
		}
	})
}

func (a *App) act(r request, title string) {
	a.working, a.problem, a.note = title, "", ""
	a.draw()
	a.ask(r, func(result answer) {
		if result.State != nil {
			a.state = result.State
		}
		a.working = ""
		if result.Error != "" {
			a.problem = a.explain(result.Error)
		}
		if result.Network != nil {
			a.network = result.Network
			a.note = a.t("读好了，在“云端网络”里", "Done. See Cloud network")
		}
		if result.Page != "" && (!strings.HasPrefix(result.Page, "https://") || a.shell.Open(result.Page) != nil) {
			a.problem = a.t("打不开浏览器", "Cannot open the browser")
		}
		if result.Link != "" {
			if r["do"] == "publish" {
				a.copy(result.Link, a.t("公开地址已复制，任何人都能打开", "The public address is copied. Anyone can open it"))
			} else {
				a.copy(result.Link, a.t("链接已复制，发给一个人即可", "The link is copied. Send it to one person"))
			}
		}
		a.draw()
		if a.problem != "" {
			a.shell.Tell(a.problem, true)
		} else if a.note != "" {
			a.shell.Tell(a.note, false)
		}
	})
}

func (a *App) copy(text, note string) {
	if a.shell.Copy(text) != nil {
		a.problem = a.t("无法复制到剪贴板，请再试一次", "Cannot copy to the clipboard. Try again")
		return
	}
	a.note = note
}

// copied is what the owner copied last. No code or address is as long as the limit.
func (a *App) copied() string {
	text := strings.TrimSpace(a.shell.Copied())
	if len(text) > 8<<10 {
		return "?"
	}
	return text
}

func (a *App) draw() { a.shell.Show(a.summary()) }

// Joined tells whether this computer belongs to a network.
func (a *App) Joined() bool { return a.state != nil && a.state.Joined }

func (a *App) summary() (Mark, string) {
	if a.state == nil {
		return Connecting, a.t("正在启动…", "Starting…")
	}
	if !a.state.Joined {
		return New, a.t("还没有接入网络", "Not joined yet")
	}
	watching, open, openWatched := 0, 0, false
	for _, share := range a.state.Status.Shares {
		watching += viewing(share.People)
		if share.Public != nil {
			open++
			openWatched = openWatched || share.Public.Watching
		}
	}
	switch a.state.Status.State {
	case "connected":
		switch {
		case watching > 0:
			return Watching, a.f("{} 人正在看", "{} viewing now", watching)
		case open > 0:
			mark := Connected
			if openWatched {
				mark = Watching
			}
			return mark, a.f("已连接，有 {} 个网页对所有人公开", "Connected. Pages open to everyone: {}", open)
		case len(a.state.Shares) == 0:
			return Connected, a.t("已连接，没有分享任何东西", "Connected. Nothing is shared")
		}
		return Connected, a.t("已连接，现在没有人在看", "Connected. Nobody is viewing")
	case "connecting":
		return Connecting, a.t("正在连接…", "Connecting…")
	case "removed":
		return Problem, a.t("管理员移除了这台电脑", "The operator removed this computer")
	}
	return Off, a.t("已断开，没有分享任何东西", "Disconnected. Nothing is shared")
}

func viewing(people []edgenode.PersonStatus) int {
	return len(slices.DeleteFunc(slices.Clone(people), func(p edgenode.PersonStatus) bool { return !p.Watching }))
}

// explain matches the program's errors by their words, most specific first.
func (a *App) explain(text string) string {
	for _, known := range [][3]string{
		{"invitation is invalid, expired", "邀请码无效、已过期或已被使用，请要一个新的", "The invitation is invalid, expired or already used. Ask for a new one"},
		{"not an invitation code", "刚复制的内容不是邀请码", "What you copied is not an invitation code"},
		{"incomplete or damaged", "邀请码不完整，请重新复制整段", "The invitation code is incomplete. Copy all of it"},
		{"missing required", "邀请码不完整，请重新复制整段", "The invitation code is incomplete. Copy all of it"},
		{"as many computers", "这个账户能接入的电脑已经满了，请先在其中一台上永久退出", "This account has as many computers as it may connect. Leave the network on one of them first"},
		{"may not connect", "这个账户不能接入电脑", "This account may not connect computers"},
		{"no more computers", "现在接入的电脑太多，请稍后再试", "Too many computers are connected. Try again later"},
		{"not verified", "这个账户的邮箱还没有验证，验证后再登录", "The email address of this account is not verified. Verify it, then sign in again"},
		{"sign-in", "登录没有完成，请再试一次", "The sign-in did not finish. Try again"},
		{"may not open pages", "这台电脑还不能公开网页，请联系网络管理员", "This computer may not open pages to everyone. Ask the network operator"},
		{"people can have a link", "这个服务的链接已经发满，请先收回所有链接", "This service has as many links as it may have. Take them back first"},
		{"not a web page", "这不是网页，不能用链接打开", "This is not a web page, so a link cannot open it"},
		{"not shared, or", "还没有连上网络，请稍等几秒再试", "Not connected yet. Try again in a few seconds"},
		{"may not see the state", "网络管理员还没有允许这台电脑查看", "The network's operator has not allowed this computer to look"},
		{"no current state", "云端暂时没有最新状态，请过几分钟再试", "The network has no current state. Try again in a few minutes"},
		{"cannot reach the network", "连不上网络，请检查网络后重试", "Cannot reach the network. Check your connection"},
		{"--allow-lan", "这是另一台设备的地址，菜单里只能分享本机服务", "That is another device. The menu shares this computer only"},
		{"target", "刚复制的内容不是端口或本机地址", "What you copied is not a port or an address on this computer"},
		{io.EOF.Error(), "分享程序停止了，没有分享任何东西。请退出后重新打开", "The sharing program stopped. Nothing is shared. Quit and open Pillars again"},
	} {
		if strings.Contains(text, known[0]) {
			return a.t(known[1], known[2])
		}
	}
	return text
}

var errNoSample = errors.New("the sample is unreadable")

// Sample shows a made-up state, to check every part of a menu that is in use.
func (a *App) Sample(raw []byte) error {
	var sample answer
	if json.Unmarshal(raw, &sample) != nil || sample.State == nil || sample.Network == nil {
		return errNoSample
	}
	a.state, a.services, a.network, a.refreshing = sample.State, sample.Services, sample.Network, true
	a.draw()
	return nil
}

// Text writes a menu as indented lines, for tests and the app's own check.
// A line that only informs starts with a hyphen.
func Text(items []Item) string {
	var text strings.Builder
	var write func([]Item, string)
	write = func(items []Item, indent string) {
		for _, item := range items {
			if item.Separator {
				continue
			}
			text.WriteString(indent)
			if item.Do == nil && item.Items == nil {
				text.WriteString("- ")
			}
			text.WriteString(item.Title + "\n")
			write(item.Items, indent+"    ")
		}
	}
	write(items, "  ")
	return text.String()
}
