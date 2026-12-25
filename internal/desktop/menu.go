package desktop

import (
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

// f fills {} in the wording of the current language, in order.
func (a *App) f(zh, en string, values ...any) string {
	text := a.t(zh, en)
	for _, value := range values {
		word, _ := value.(string)
		if number, ok := value.(int); ok {
			word = strconv.Itoa(number)
		}
		text = strings.Replace(text, "{}", word, 1)
	}
	return text
}

func info(title string) Item { return Item{Title: title} }

var separator = Item{Separator: true}

func (a *App) action(title string, r request, working string) Item {
	return Item{Title: title, Do: func() { a.act(r, working) }}
}

// Items is the whole menu as it is now.
func (a *App) Items() []Item {
	_, title := a.summary()
	items := []Item{info(title)}
	if a.working != "" {
		items = append(items, info(a.working))
	}
	if a.note != "" {
		items = append(items, info("✓ "+a.note))
	}
	if a.problem != "" {
		items = append(items, info("⚠ "+a.problem))
	} else if a.state != nil && a.state.Failure != "" {
		items = append(items, info("⚠ "+a.explain(a.state.Failure)))
	}
	items = append(items, separator)
	if a.state != nil && a.working == "" {
		signIn := func() { a.act(request{"do": "signin"}, a.t("正在打开浏览器…", "Opening your browser…")) }
		switch {
		case a.state.Joined:
			items = append(items, a.joined()...)
		case a.state.SigningIn:
			items = append(items,
				info(a.t("请在浏览器里完成登录", "Finish signing in in your browser")),
				Item{Title: a.t("重新打开登录页", "Open the sign-in page again"), Do: signIn},
				a.action(a.t("取消登录", "Cancel"), request{"do": "cancel"}, a.t("正在取消…", "Cancelling…")))
		default:
			items = append(items,
				Item{Title: a.t("用账户登录…", "Sign in…"), Do: signIn},
				Item{Title: a.t("用刚复制的邀请码接入", "Join with the copied invitation code"), Do: func() {
					a.act(request{"do": "join", "code": a.copied()}, a.t("正在接入…", "Joining…"))
				}},
				info(a.t("接入后，要你自己选出服务才会分享", "Nothing is shared until you pick a service")))
		}
	}
	login := a.shell.OpensAtLogin()
	return append(items, separator,
		Item{Title: a.t("登录时打开", "Open at login"), Checked: login, Do: func() {
			a.problem = ""
			if err := a.shell.SetOpensAtLogin(!login); err != nil {
				a.problem = err.Error()
				a.shell.Tell(a.problem, true)
			}
		}},
		Item{Title: a.t("停止分享并退出", "Stop sharing and quit"), Do: a.shell.Quit})
}

func (a *App) joined() []Item {
	status := a.state.Status
	if status.State == "removed" {
		return []Item{a.action(a.t("清除旧身份，以便重新接入", "Clear the old identity to join again"), request{"do": "leave"}, a.t("正在清除…", "Clearing…"))}
	}
	items := []Item{info(a.t("这台电脑：", "This computer: ") + a.state.Node)}
	if a.state.Account != "" {
		items = append(items, info(a.t("账户：", "Account: ")+a.state.Account))
	}
	for _, share := range a.state.Shares {
		items = append(items, a.share(share))
	}
	items = append(items, Item{Title: a.t("分享一个服务", "Share a service"), Items: a.choices()})
	if status.MayLook {
		items = append(items, a.networkItem())
	}
	items = append(items, separator)
	if status.State == "connected" || status.State == "connecting" {
		items = append(items, a.action(a.t("全部断开", "Disconnect"), request{"do": "stop"}, a.t("正在断开…", "Disconnecting…")))
	} else {
		items = append(items, a.action(a.t("连接", "Connect"), request{"do": "start"}, a.t("正在连接…", "Connecting…")))
	}
	again := a.t("再次接入需要新的邀请码", "Returning needs a new invitation")
	if a.state.Account != "" {
		again = a.t("以后可以重新登录接入", "You can sign in again later")
	}
	return append(items, Item{Title: a.t("永久退出这个网络", "Leave this network for good"), Items: []Item{
		info(again),
		a.action(a.t("确认：删除这台电脑的身份和分享", "Confirm: delete this computer's identity and shares"), request{"do": "leave"}, a.t("正在退出网络…", "Leaving…")),
	}})
}

// mine tells whether the owner may give out links without an operator.
func (a *App) mine() bool { return a.state.Account != "" || a.state.Status.MayPublish }

func (a *App) share(share edgenode.Share) Item {
	var status edgenode.ShareStatus
	if i := slices.IndexFunc(a.state.Status.Shares, func(s edgenode.ShareStatus) bool { return s.Name == share.Name }); i >= 0 {
		status = a.state.Status.Shares[i]
	}
	approved, watching := status.State == "approved", viewing(status.People)
	var summary string
	switch {
	case slices.Contains(a.state.Down, share.Name):
		summary = a.t("服务没有运行", "not running")
	case status.Public != nil:
		summary = a.t("任何人都能打开", "open to everyone")
	case !approved && a.mine():
		summary = a.t("还没有人能打开", "nobody can open it yet")
	case !approved:
		summary = a.t("等管理员批准", "waiting for the operator")
	case watching > 0:
		summary = a.f("{} 人正在看", "{} viewing", watching)
	case a.mine() && len(status.People) == 1:
		summary = a.t("1 条链接有效", "1 link")
	case a.mine():
		summary = a.f("{} 条链接有效", "{} links", len(status.People))
	default:
		summary = a.t("已批准", "approved")
	}
	items := []Item{info(share.Target)}
	if approved && status.Access != "people" {
		items = append(items, info(a.t("网络里的程序可以使用", "Programs in the network can use it")))
	}
	for _, person := range status.People {
		name := person.Name // the network numbers the people an owner gives links to
		if number, guest := strings.CutPrefix(name, "Guest "); guest {
			name = a.t("访客 ", "Guest ") + number
		}
		if person.Watching {
			items = append(items, info("● "+name+a.t("，正在看", ", viewing")))
		} else {
			items = append(items, info("○ "+name))
		}
	}
	items = append(items, separator)
	if a.mine() {
		items = append(items,
			a.action(a.t("复制给一个人的链接", "Copy a link for one person"), request{"do": "link", "name": share.Name}, a.t("正在生成链接…", "Making a link…")),
			info(a.t("每人一条，只认第一个打开的浏览器，最长 7 天", "One each. It stays with the first browser, for up to 7 days")))
		if approved {
			items = append(items, a.action(a.t("收回所有链接", "Take back all links"), request{"do": "unlink", "name": share.Name}, a.t("正在收回…", "Taking back…")))
		}
		items = append(append(items, separator), a.public(share, status.Public)...)
	}
	items = append(items, a.action(a.t("停止分享", "Stop sharing"), request{"do": "unshare", "name": share.Name}, a.t("正在停止…", "Stopping…")))
	return Item{Title: share.Name + a.t("：", ": ") + summary, Items: items}
}

// public opens a page to everyone, where the network's operator allows it.
func (a *App) public(share edgenode.Share, open *edgenode.PublicStatus) []Item {
	if !a.state.Status.MayPublish {
		return nil
	}
	if open != nil {
		return []Item{
			info(a.t("任何人都能打开，到 ", "Anyone can open it until ") + clock(open.Until)),
			{Title: a.t("复制公开地址", "Copy the public address"), Do: func() {
				a.problem = ""
				a.copy(open.Address, a.t("公开地址已复制", "The public address is copied"))
			}},
			a.action(a.t("停止公开，个人链接仍有效", "Close it to everyone. Personal links stay"), request{"do": "unpublish", "name": share.Name}, a.t("正在停止公开…", "Closing…")),
			separator,
		}
	}
	// A program that others could take over is never opened to everyone from here.
	if slices.ContainsFunc(a.services, func(s edgenode.Service) bool { return s.Sensitive != "" && share.Target == local(s.Port) }) {
		return nil
	}
	choice := func(title string, hours int) Item {
		return a.action(title, request{"do": "publish", "name": share.Name, "hours": hours}, a.t("正在公开…", "Opening to everyone…"))
	}
	return []Item{{Title: a.t("公开给所有人", "Open to everyone"), Items: []Item{
		info(a.t("不用链接，任何人都能使用这个网页的全部功能", "Anyone can use everything on this page, without a link")),
		choice(a.t("公开 1 小时", "For 1 hour"), 1), choice(a.t("公开 1 天", "For 1 day"), 24), choice(a.t("公开 7 天", "For 7 days"), 168),
	}}, separator}
}

func (a *App) choices() []Item {
	var items, apps []Item
	for _, service := range a.services {
		if slices.ContainsFunc(a.state.Shares, func(s edgenode.Share) bool { return s.Target == local(service.Port) }) {
			continue
		}
		title := service.Program + "  :" + strconv.Itoa(service.Port)
		ask := func(confirm bool) func() {
			return func() {
				a.act(request{"do": "share", "name": shareName(service.Program, service.Port), "target": strconv.Itoa(service.Port), "confirmSensitive": confirm}, a.t("正在请求分享…", "Asking to share…"))
			}
		}
		item := Item{Title: title, Do: ask(false)}
		if service.Sensitive != "" {
			item = Item{Title: "⚠ " + title, Items: []Item{
				info(a.t("别人可能借此控制这台电脑，或借用它上网", "Others could control this computer or use its connection")),
				info("(" + service.Sensitive + ")"),
				{Title: a.t("我了解风险，仍要分享", "I understand the risk, share it"), Do: ask(true)},
			}}
		}
		if service.App {
			apps = append(apps, item)
		} else {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		items = append(items, info(a.t("没有找到正在运行的服务", "No running service was found")))
	}
	if len(apps) > 0 {
		items = append(items, Item{Title: a.t("应用自己的端口", "Ports of installed apps"), Items: apps})
	}
	then := a.t("管理员批准后，对方才能打开", "Others can open it only after the operator approves")
	if a.mine() {
		then = a.t("选好后，再给每个人复制一条链接", "Then copy a link for each person")
	}
	return append(items, separator, Item{Title: a.t("用刚复制的端口或地址", "Use the copied port or address"), Do: func() {
		target := a.copied()
		port, _ := strconv.Atoi(target[strings.LastIndex(target, ":")+1:])
		a.act(request{"do": "share", "name": shareName("web", port), "target": target}, a.t("正在请求分享…", "Asking to share…"))
	}}, info(then))
}

func local(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

// shareName keeps to lowercase letters, digits and hyphens.
func shareName(program string, port int) string {
	word := strings.Join(strings.FieldsFunc(strings.ToLower(program), func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }), "-")
	word = strings.TrimSuffix(word[:min(len(word), 30)], "-")
	if word == "" || word[0] < 'a' {
		word = "web"
	}
	return word + "-" + strconv.Itoa(port)
}

func clock(at time.Time) string { return at.Local().Format("2006-01-02 15:04") }

// networkItem shows what the network sends for this computer's identity.
func (a *App) networkItem() Item {
	read := func(title string) Item {
		return a.action(title, request{"do": "network"}, a.t("正在读取…", "Reading…"))
	}
	items := []Item{read(a.t("读取状态", "Read its state"))}
	if a.network != nil {
		items = []Item{
			info(a.t("更新于 ", "As of ") + clock(a.network.At)),
			a.part(a.t("网络体检", "Network check"), a.network.Paths), a.part(a.t("集群信任", "Cluster trust"), a.network.Trust), a.part(a.t("公网入口", "Public entrances"), a.network.Edges),
			separator, read(a.t("重新读取", "Read again")),
		}
	}
	return Item{Title: a.t("云端网络（只看不改）", "Cloud network (read only)"), Items: items}
}

func (a *App) part(title string, part edgenode.NetworkPart) Item {
	switch {
	case part.State == "absent":
		return info(title + a.t("：没有安装", ": not installed"))
	case part.State == "forbidden":
		return info(title + a.t("：没有查看权限", ": no permission to read"))
	case part.State != "read":
		return info(title + a.t("：没有读到", ": could not be read"))
	case len(part.Items) == 0:
		return info(title + a.t("：没有内容", ": nothing there"))
	}
	var counts []string
	for _, state := range [][3]string{{"ok", "{} 个正常", "{} fine"}, {"problem", "{} 个有问题", "{} with problems"}, {"unknown", "{} 个未知", "{} unknown"}, {"off", "{} 个已停用", "{} off"}} {
		if count := len(slices.DeleteFunc(slices.Clone(part.Items), func(i edgenode.NetworkItem) bool { return i.State != state[0] })); count > 0 {
			counts = append(counts, a.f(state[1], state[2], count))
		}
	}
	var items []Item
	for _, item := range part.Items {
		sign := map[string]string{"ok": "● ", "problem": "⚠ ", "off": "– "}[item.State]
		if sign == "" {
			sign = "? "
		}
		text := sign + item.Name
		if item.State != "ok" && item.Detail != "" {
			text += a.t("：", ": ") + a.reason(item.Detail)
		}
		if item.Millis > 0 {
			text += a.f("，{} 毫秒", ", {} ms", item.Millis)
		}
		if item.Total > 0 {
			text += a.f("，{}/{} 个服务可用", ", {}/{} services ready", item.Ready, item.Total)
		}
		items = append(items, info(text))
	}
	if part.More > 0 {
		items = append(items, info(a.f("还有 {} 个没有列出", "{} more not listed", part.More)))
	}
	return Item{Title: title + a.t("：", ": ") + strings.Join(counts, a.t("，", ", ")), Items: items}
}

func (a *App) reason(word string) string {
	known, ok := map[string][2]string{
		"NoEvidence": {"还没有测量数据", "not measured yet"}, "EvidenceExpired": {"测量数据过期了", "the measurement is out of date"},
		"RequiredEvidenceUnavailable": {"缺少测量数据", "measurements are missing"}, "TLSFailedOrIncomplete": {"加密连接测试没有完成", "the encrypted connection test did not finish"},
		"NoConnectionEvidence": {"已互信，没有近期的连接数据", "trusted, no recent connection data"}, "NotConnected": {"已互信，但现在没连上", "trusted, but not connected now"},
		"NotConfirmed": {"还没有双方确认", "not confirmed by both sides"}, "Suspended": {"已暂停", "suspended"}, "Disabled": {"已关闭", "turned off"}, "Draining": {"正在停用", "being drained"},
	}[word]
	if !ok {
		return word
	}
	return a.t(known[0], known[1])
}
