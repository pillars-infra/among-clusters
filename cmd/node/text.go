package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

// People in a terminal read these texts. Programs, and people who add --json,
// get the same values as JSON, whose names and words stay the same.

var plainJSON bool

var chinese = func() bool {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if value := os.Getenv(name); value != "" {
			return strings.HasPrefix(value, "zh")
		}
	}
	return false
}()

func t(zh, en string) string {
	if chinese {
		return zh
	}
	return en
}

func isTerminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// hasBrowser is false where opening one would fail or show it to nobody: over
// SSH, and on Linux without a desktop.
func hasBrowser() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	return runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

func showCode(code edgenode.DeviceCode) {
	fmt.Fprintf(os.Stderr, t("在手机或另一台电脑的浏览器里打开：\n\n    %s\n\n输入这个代码并登录：\n\n    %s\n\n代码 %d 分钟内有效。不要把它发给别人。正在等待…\n",
		"Open this address in a browser on your phone or another computer:\n\n    %s\n\nEnter this code and sign in:\n\n    %s\n\nThe code lasts %d minutes. Do not send it to anybody. Waiting...\n"),
		code.Page, code.Code, int(code.Lasts/time.Minute))
}

type (
	joined struct {
		Joined  bool   `json:"joined"`
		Node    string `json:"node"`
		Account string `json:"account,omitempty"`
		Next    string `json:"next"`
	}
	sharedNow struct {
		Share edgenode.Share `json:"share"`
		Next  string         `json:"next"`
	}
	versionInfo struct {
		Version string `json:"version"`
	}
	done struct {
		OK bool `json:"ok"`
	}
)

func clock(at time.Time) string { return at.Local().Format("2006-01-02 15:04") }

// describe is empty for values that are only shown as JSON.
func describe(value any) string {
	switch v := value.(type) {
	case joined:
		who := v.Node
		if v.Account != "" {
			who += " (" + v.Account + ")"
		}
		text := t("已登记为 ", "Connected as ") + who + t("。现在还没有分享任何东西。\n接下来：\n", ". Nothing is shared yet.\nNext:\n")
		if runtime.GOOS != "windows" {
			text += t("  among-node service on       在后台保持连接，重启后自动连回\n", "  among-node service on       stay connected in the background, also after a restart\n")
		}
		return text + t("  among-node up               只在这个窗口开着时连接\n  among-node share web 3000   分享本机 3000 端口的网页", "  among-node up               stay connected while this window is open\n  among-node share web 3000   share the web page on port 3000")
	case sharedNow:
		text := fmt.Sprintf(t("已把 %s 设为可分享的服务，名字是 %s。", "%s can now be shared under the name %s."), v.Share.Target, v.Share.Name)
		if strings.Contains(v.Next, "among-node link") {
			return text + fmt.Sprintf(t("\n现在还没有人能打开。给每个人生成一条链接：among-node link %s", "\nNobody can open it yet. Make a link for each person: among-node link %s"), v.Share.Name)
		}
		return text + t("\n网络管理员批准后，别人才能使用。", "\nNobody can use it until the network's operator approves it.")
	case edgenode.VisitorLink:
		return fmt.Sprintf(t("把这条链接发给一个人，有效期到 %s，只认第一个打开它的浏览器：\n%s", "Send this link to one person. It lasts until %s and works only in the first browser that opens it:\n%s"), clock(v.ExpiresAt), v.Link)
	case edgenode.PublicStatus:
		return fmt.Sprintf(t("任何人都能打开这个地址，直到 %s：\n%s", "Anyone can open this address until %s:\n%s"), clock(v.Until), v.Address)
	case versionInfo:
		return v.Version
	case done:
		return t("好了。", "Done.")
	case serviceState:
		switch {
		case !v.On:
			return t("后台连接：关闭。", "Background service: off.")
		case !v.Running:
			return t("后台连接：已打开，但现在没有在运行。用 among-node status 查看原因，再用 among-node service on 启动。", "Background service: on, but not running now. See among-node status, then start it with among-node service on.")
		}
		text := t("后台连接：正在运行，重启后会自动连回。", "Background service: running. It connects again after a restart.")
		if v.Note != "" {
			_, fix, _ := strings.Cut(v.Note, "can run: ")
			text = t("后台连接：正在运行，但你退出登录后就会停止。要一直运行，请管理员执行：\n  ", "Background service: running, but it ends when you sign out. To keep it running, an administrator can run:\n  ") + fix
		}
		return text
	case edgenode.LocalView:
		return describeView(v)
	}
	return ""
}

func describeView(v edgenode.LocalView) string {
	if !v.Joined {
		return t("还没有接入。运行 among-node login 登录。", "Not connected yet. Sign in with among-node login.")
	}
	state := map[string]string{
		"connected":  t("已连接", "connected"),
		"connecting": t("正在连接", "connecting"),
		"removed":    t("已被网络管理员移除", "removed by the network's operator"),
		"stopped":    t("未连接", "not connected"),
	}[v.Status.State]
	text := v.Node + t("：", ": ") + state
	if v.Account != "" {
		text += "\n" + t("账户：", "Account: ") + v.Account
	}
	if v.Status.State == "stopped" {
		text += "\n" + t("用 among-node service on 或 among-node up 连接。", "Connect with among-node service on or among-node up.")
	}
	if len(v.Shares) == 0 {
		return text + "\n" + t("没有分享任何东西。", "Nothing is shared.")
	}
	text += "\n" + t("分享：", "Shares:")
	known := map[string]edgenode.ShareStatus{}
	for _, share := range v.Status.Shares {
		known[share.Name] = share
	}
	for _, share := range v.Shares {
		text += fmt.Sprintf("\n  %s  %s  ", share.Name, share.Target)
		status := known[share.Name]
		switch {
		case status.State == "approved" && status.ExpiresAt != nil:
			text += t("开放到 ", "open until ") + clock(*status.ExpiresAt)
		case v.Status.State != "connected":
			text += t("现在打不开", "not reachable now")
		case v.Account != "":
			text += t("还没有人能打开", "nobody can open it yet")
		default:
			text += t("等待管理员批准", "waiting for the operator's approval")
		}
		for _, down := range v.Down {
			if down == share.Name {
				text += t("，但本机上的程序没有运行", ", but the program on this computer is not running")
			}
		}
		if status.Public != nil {
			text += "\n    " + t("所有人可见：", "open to everyone: ") + status.Public.Address
		}
		for _, person := range status.People {
			text += "\n    " + person.Name
			if person.Watching {
				text += t("，正在看", ", viewing now")
			}
		}
	}
	return text
}

// explain translates the errors people meet most. The others stay in English.
func explain(err error) string {
	if !chinese {
		return err.Error()
	}
	for _, known := range []struct{ part, zh string }{
		{"already joined as", "这台电脑已经接入了。要换账户，先运行 among-node leave。"},
		{"code expired", "代码过期了，请重新运行 among-node login。"},
		{"as many computers as it may connect", "这个账户能接入的电脑已经满了。请先在其中一台上运行 among-node leave。"},
		{"email address of this account is not verified", "这个账户的邮箱还没有验证。请先完成验证再登录。"},
		{"cannot reach the network", "连不上网络，请检查这台电脑能否上网。"},
		{"has not joined a network", "这台电脑还没有接入。请先运行 among-node login。"},
		{"is not connected yet", "这台电脑还没有接入。请先运行 among-node login。"},
		{"sign-in was cancelled", "登录已取消。"},
		{"does not offer codes yet", "这个网络还不支持用代码登录，请在有浏览器的电脑上运行 among-node login。"},
		{"already connected in the background", "后台连接已经在运行，不需要再开一个。要停掉它，运行 among-node service off。"},
	} {
		if strings.Contains(err.Error(), known.part) {
			return known.zh
		}
	}
	return err.Error()
}
