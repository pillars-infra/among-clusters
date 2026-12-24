// The operator's console.
"use strict";
Pillars.console = (root) => {
  const { h, t, call, dialog, latch, wire, ago, left, clock, size } = Pillars;
  const open = new Set(); // shares whose requests are shown
  const requests = new Map();
  let allActivity = false, canLogin = false, now = Date.now(), view;

  const act = async (action, body, done) => {
    try { await call(`/api/${action}`, body); if (done) Pillars.toast(done); } catch (error) { Pillars.toast(Pillars.explain(error)); }
    view.refresh();
  };
  const ask = (title, text, action, run) => dialog({ title, body: h("p", {}, text), action, kind: "ask", submit: async () => { await run(); view.refresh(); } });
  const key = (node, share) => `${node}/${share.name}`;

  const inviteComputer = () => dialog({
    title: t("邀请一台电脑", "Invite a computer"),
    body: [
      h("label", {}, t("给这台电脑起个名字", "Name this computer"), h("input", { type: "text", name: "node", required: true, autofocus: true, maxLength: 40, placeholder: "alice-mac", autocomplete: "off", autocapitalize: "none", spellcheck: false }),
        h("small", {}, t("小写字母、数字和连字符。对方接入后，什么都不会自动开放。", "Lowercase letters, digits and hyphens. Joining opens nothing by itself."))),
      Pillars.durations(86400)],
    action: t("生成邀请", "Create invitation"),
    submit: async (form) => {
      const invite = await call("/api/invite", { node: form.get("node").trim(), ttlSeconds: Number(form.get("ttl")) });
      view.refresh();
      const text = t(
        `你好，这是接入我们网络的邀请，${clock(invite.expiresAt)} 前有效，只能用一次。\n\n1. 在你电脑的 Claude Code 里运行：\nclaude plugin marketplace add pillars-infra/among-clusters\nclaude plugin install pillars@pillars-cloud\n\n2. 对它说“用这个邀请码接入我的电脑”，并贴上：\n${invite.code}\n\n接入后不会自动分享任何东西，由你决定分享什么。\n\n没有 Claude Code：从 https://github.com/pillars-infra/among-clusters/releases 下载 among-node，运行 among-node panel，在打开的页面里贴上邀请码。`,
        `Hello, this invitation connects your computer to our network. It works once, until ${clock(invite.expiresAt)}.\n\n1. In Claude Code on your computer, run:\nclaude plugin marketplace add pillars-infra/among-clusters\nclaude plugin install pillars@pillars-cloud\n\n2. Tell it "connect my computer with this invitation code" and paste:\n${invite.code}\n\nNothing is shared by joining. You decide what to share.\n\nWithout Claude Code: download among-node from https://github.com/pillars-infra/among-clusters/releases, run among-node panel and paste the code into the page that opens.`);
      const field = h("textarea", { readOnly: true, rows: 9, "aria-label": t("邀请内容", "Invitation") }, text);
      return { title: t(`把这段话发给 ${invite.node} 的主人`, `Send this to the owner of ${invite.node}`), body: [h("p", { className: "quiet" }, t("请私下发送。拿到邀请码的人就能以这个名字接入。邀请码只显示这一次。", "Send it privately. Whoever has the code can join under this name. It is shown only once.")), field, h("button", { type: "button", className: "main", onclick: () => Pillars.copy(text, field) }, t("复制", "Copy"))] };
    },
  });

  const showLink = (person, node, share) => {
    if (person.email) {
      const address = h("textarea", { readOnly: true, rows: 2, "aria-label": t("页面地址", "Page address") }, person.link);
      return { title: t(`把地址发给 ${person.name}`, `Send the address to ${person.name}`), body: [
        h("p", {}, t(`${person.name} 用 ${person.email} 登录后就能打开，可以换设备。别人拿到地址也打不开。`, `${person.name} opens it by signing in as ${person.email}, on any device. The address alone is no use to others.`)),
        address, h("button", { type: "button", className: "main", onclick: () => Pillars.copy(person.link, address) }, t("复制地址", "Copy address")),
        h("p", { className: "quiet small" }, t(`到 ${clock(person.expiresAt)} 为止，每次登录保持 12 小时。`, `Until ${clock(person.expiresAt)}. Each sign-in lasts 12 hours.`))] };
    }
    const field = h("textarea", { readOnly: true, rows: 3, "aria-label": t("访问链接", "Visitor link") }, person.link);
    return { title: t(`${person.name} 的链接`, `${person.name}'s link`), body: [
      h("p", {}, t(`只发给 ${person.name}。第一个打开它的浏览器会被记住，转发给别人就打不开了。`, `Send it only to ${person.name}. The first browser that opens it is remembered, so forwarding it later does not work.`)),
      field,
      h("button", { type: "button", className: "main", onclick: () => Pillars.copy(person.link, field) }, t("复制链接", "Copy link")),
      h("p", { className: "quiet small" }, t(`可打开 ${node} 上的 ${share}，到 ${clock(person.expiresAt)} 为止。链接只显示这一次，之后可以换新的。`, `Opens ${share} on ${node} until ${clock(person.expiresAt)}. The link is shown once; you can make a new one later.`))] };
  };
  const inviteVisitor = (node, share) => ({
    title: t(`让谁打开 ${share}？`, `Who may open ${share}?`),
    body: [h("label", {}, t("姓名", "Name"), h("input", { type: "text", name: "name", required: true, autofocus: true, maxLength: 40, autocomplete: "off", placeholder: t("例如：李雷", "For example: Alice") }), h("small", {}, t("一人一条链接，这样能看到是谁在看，也能单独收回。", "One link per person, so you can see who is watching and take back one link at a time."))),
      canLogin && h("label", {}, t("邮箱（可不填）", "Email (optional)"), h("input", { type: "email", name: "email", maxLength: 254, autocomplete: "off", placeholder: "alice@example.com" }), h("small", {}, t("填了邮箱，对方要用它登录公司账号才能打开；不填就用专属链接。", "With an email, the person signs in with that account. Without one, they get a personal link.")))],
    action: t("生成链接", "Create link"),
    cancel: t("以后再说", "Later"),
    submit: async (form) => { const person = await call("/api/invite-visitor", { node, share, name: form.get("name"), email: form.get("email") || "" }); view.refresh(); return showLink(person, node, share); },
  });
  const approve = (node, share, people) => {
    const renewing = share.state === "approved";
    const web = people && !share.sensitive;
    dialog({
      title: renewing ? t(`延长 ${share.name}`, `Extend ${share.name}`) : t(`批准 ${share.name}？`, `Approve ${share.name}?`),
      body: [
        h("p", {}, t("电脑 ", "Computer "), h("strong", {}, node.name), t("，地址 ", ", address "), h("code", {}, share.target)),
        share.sensitive && h("p", { className: "note warn" }, t(`这个地址通常是远程控制（${share.sensitive}）。批准后，能连上它的人可能控制整台电脑。`, `This address is usually remote control (${share.sensitive}). People who reach it may control the whole computer.`)),
        !renewing && Pillars.radios("access", t("谁能用", "Who can use it"), [
          ...(web ? [["people", t("指定的人（网页）", "Named people (web page)"), t("每人一条链接，能看到谁在看，可以单独收回。", "One link each. You see who is watching and can take back a single link.")]] : []),
          ["network", t("网络里的程序", "Programs in the network"), t("开一个端口，没有登录。适合数据库等非网页服务。", "Opens a port without a login. For databases and other services that are not web pages.")]], web ? "people" : "network"),
        Pillars.durations(86400),
        h("p", { className: "quiet small" }, t("到时自动关闭。对方换了地址，批准也会立即失效。", "It closes by itself at the end. If the owner changes the address, the approval stops at once."))],
      action: renewing ? t("延长", "Extend") : t("批准", "Approve"),
      kind: "ask",
      submit: async (form) => {
        const access = renewing ? share.access : form.get("access");
        await call("/api/approve", { node: node.name, share: share.name, target: share.target, access, ttlSeconds: Number(form.get("ttl")) });
        view.refresh();
        return access === "people" && !renewing ? inviteVisitor(node.name, share.name) : null;
      },
    });
  };

  const personRow = (node, share, person, live) => h("li", {},
    h("span", { className: live && person.state === "watching" ? "dot on" : "dot" }),
    h("span", {}, h("b", {}, person.name), h("span", { className: "quiet small" }, person.email && `${person.email} · `,
      person.state === "unopened" ? person.email ? t("还没登录", "has not signed in") : t("还没打开链接", "has not opened the link") :
        [live && person.state === "watching" ? t("正在看", "watching now") : person.lastSeen ? t(`${ago(person.lastSeen, now)}看过`, `seen ${ago(person.lastSeen, now)}`) : t("已打开", "opened"), person.browser, `${person.requests} ${t("次请求", "requests")}`, size(person.bytes)].filter(Boolean).join(" · "))),
    h("span", { className: "row" },
      !(person.email && person.state === "unopened") && h("button", { type: "button", className: "plain", "data-key": `relink-${person.id}`, onclick: () => dialog({ title: person.email ? t(`让 ${person.name} 重新登录？`, `Sign ${person.name} out?`) : t(`给 ${person.name} 换新链接？`, `New link for ${person.name}?`), body: h("p", {}, person.email ? t("所有设备立即退出，需要重新登录才能打开。设备丢失时用这个。", "Every device is signed out at once and must sign in again. Use this when a device is lost.") : t("旧链接和正在使用的浏览器会立即失效。换手机或换电脑时用这个。", "The old link and the browser that used it stop working at once. Use this when they change device.")), action: person.email ? t("全部退出", "Sign out") : t("换新链接", "Create new link"), submit: async () => { const next = await call("/api/relink-visitor", { id: person.id }); view.refresh(); return showLink(next, node.name, share.name); } }) }, person.email ? t("退出登录", "Sign out") : t("换链接", "New link")),
      h("button", { type: "button", className: "plain", "data-key": `remove-${person.id}`, onclick: () => act("remove-visitor", { id: person.id }, t(`${person.name} 已不能访问`, `${person.name} no longer has access`)) }, t("收回", "Remove"))));

  const requestTable = (id) => {
    const rows = requests.get(id);
    if (!rows) return h("p", { className: "quiet" }, t("正在读取…", "Loading…"));
    if (!rows.length) return h("p", { className: "quiet small" }, t("还没有请求。", "No requests yet."));
    return h("div", { className: "requests" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, t("时间", "Time")), h("th", {}, t("谁", "Who")), h("th", {}, t("页面", "Page")), h("th", { className: "number" }, t("结果", "Result")), h("th", { className: "number" }, t("用时", "Time taken")))),
      h("tbody", {}, rows.slice(0, 30).map((item) => h("tr", {}, h("td", {}, new Date(item.at).toLocaleTimeString()), h("td", {}, item.visitor), h("td", {}, h("code", {}, `${item.method} ${item.path}`)), h("td", { className: item.status >= 400 ? "number bad" : "number" }, item.status || "–"), h("td", { className: "number" }, `${item.millis} ms`))))));
  };
  const loadRequests = async (node, share) => { requests.set(`${node}/${share}`, await call("/api/requests", { node, share }).catch(() => [])); };

  const shareView = (node, share, state) => {
    const id = key(node.name, share), waiting = share.state === "pending" || share.state === "changed", live = share.state === "approved" && !state.paused;
    const visitors = share.visitors || [], watching = visitors.filter((person) => person.state === "watching").length;
    const owner = share.state === "withdrawn-by-owner" ? "open" : "shut", operator = waiting ? "wait" : "shut";
    const problem = state.paused && !waiting ? t("已全部暂停，现在谁也打不开。", "Everything is paused. Nobody can open it now.") :
      share.state === "changed" ? t("主人换了地址，原来的批准已经失效。核对新地址后再决定。", "The owner changed the address, so the earlier approval stopped. Check the new address before you decide.") :
        share.state === "withdrawn-by-owner" ? t("电脑主人已经停止分享。重新分享同一个地址后会自动恢复。", "The owner stopped sharing. It resumes if they share the same address again.") :
          share.state === "offline" ? t("电脑不在线，连上后自动恢复。", "The computer is offline. It resumes when it reconnects.") :
            share.down ? t("电脑在线，但这个服务没有运行，请让主人启动它。", "The computer is online but this service is not running. Ask the owner to start it.") : "";
    return h("li", { className: waiting ? "share waiting" : "share" },
      h("div", { className: "link" },
        h("div", { className: "end" }, h("strong", {}, share.name), h("span", { className: "quiet small" }, node.name), h("br"), h("code", {}, share.target)),
        wire(owner === "shut" && node.online), latch(owner, owner === "shut" ? t("主人同意", "Owner agreed") : t("主人已停止", "Owner stopped")),
        wire(owner === "shut" && !waiting && node.online), latch(operator, waiting ? t("等你批准", "Your approval") : t("你已批准", "You approved")),
        wire(live && node.online && !share.down),
        h("div", { className: "end" }, waiting ? h("strong", { className: "quiet" }, t("还没有人能用", "Nobody yet")) : !live || share.down ? [h("strong", { className: "quiet" }, t("现在打不开", "Not reachable now")), h("span", { className: "quiet small" }, left(share.expiresAt, now))] : share.access === "people" ?
          [h("strong", {}, watching ? t(`${watching} 人正在看`, `${watching} watching`) : t(`${visitors.length} 人可访问`, visitors.length === 1 ? "1 person" : `${visitors.length} people`)), h("span", { className: "quiet small" }, left(share.expiresAt, now))] :
          [h("strong", {}, t("网络里的程序", "Network programs")), h("span", { className: "quiet small" }, left(share.expiresAt, now))])),
      problem && h("p", { className: share.down || share.state === "changed" ? "note warn" : "note" }, problem),
      waiting && share.sensitive && h("p", { className: "note warn" }, t(`注意：这通常是远程控制（${share.sensitive}）。`, `Careful: this is usually remote control (${share.sensitive}).`)),
      waiting && h("div", { className: "row" }, h("button", { type: "button", className: "ask", "data-key": `approve-${id}`, onclick: () => approve(node, share, state.people) }, t("查看并批准", "Review and approve")), h("span", { className: "quiet small" }, t("不批准就不会开放。", "Nothing opens unless you approve."))),
      !waiting && share.access === "network" && share.address && h("p", { className: "small" }, t("地址 ", "Address "), h("code", {}, share.address), h("span", { className: "quiet" }, t("（没有登录，能连到它的人都能用）", " (no login: anyone who can reach it can use it)"))),
      live && share.public && h("p", { className: "note warn" }, t(`任何人都能打开，到 ${clock(share.public.until)} 为止。地址 `, `Anyone can open it until ${clock(share.public.until)}. Address `), h("code", {}, share.public.address)),
      visitors.length > 0 && h("ul", { className: "people" }, visitors.map((person) => personRow(node, share, person, live && !share.down))),
      !waiting && h("div", { className: "row" },
        share.access === "people" && h("button", { type: "button", className: "main", "data-key": `add-${id}`, onclick: () => dialog(inviteVisitor(node.name, share.name)) }, t("邀请一个人", "Invite a person")),
        share.state === "approved" && h("button", { type: "button", "data-key": `renew-${id}`, onclick: () => approve(node, share, state.people) }, t("延长", "Extend")),
        h("button", { type: "button", "data-key": `stop-${id}`, onclick: () => ask(t(`停止分享 ${share.name}？`, `Stop sharing ${share.name}?`), t("所有人立即断开，访问名单也会清空。", "Everyone is disconnected at once and the list of people is cleared."), t("停止", "Stop"), () => call("/api/withdraw", { node: node.name, share: share.name })) }, t("停止", "Stop")),
        share.access === "people" && h("button", { type: "button", className: "plain", "aria-expanded": String(open.has(id)), "data-key": `requests-${id}`, onclick: async () => { if (open.delete(id)) return view.redraw(); open.add(id); view.redraw(); await loadRequests(node.name, share.name); view.redraw(); } }, open.has(id) ? t("收起请求记录", "Hide requests") : t("请求记录", "Requests"))),
      open.has(id) && !waiting && requestTable(id));
  };

  const sentence = (event) => {
    const who = event.by === "operator" && event.actor === "command line" ? t("命令行", "Command line") : event.actor, share = event.share, node = event.node, detail = event.detail;
    const texts = {
      "computer-invited": [`${who} 邀请了电脑 ${node}`, `${who} invited computer ${node}`],
      "computer-joined": detail ? [`${detail} 登录账户接入了 ${node}`, `${detail} signed in and connected ${node}`] : [`${node} 接入了网络`, `${node} joined`],
      "computer-left": [`${node} 退出了网络`, `${node} left`],
      "links-removed": [`${node} 收回了 ${share} 的全部链接`, `${node} took back every ${share} link`],
      "account-blocked": [`${who} 禁止了账户 ${detail}`, `${who} blocked the account ${detail}`],
      "account-unblocked": [`${who} 恢复了账户 ${detail}`, `${who} unblocked the account ${detail}`],
      "computer-removed": [`${who} 移除了 ${node}`, `${who} removed ${node}`],
      "share-requested": [`${node} 请求分享 ${share}（${detail}）`, `${node} asked to share ${share} (${detail})`],
      "share-stopped": [`${node} 停止分享 ${share}`, `${node} stopped sharing ${share}`],
      approved: [`${who} 批准了 ${node} 的 ${share}`, `${who} approved ${share} on ${node}`],
      withdrawn: [`${who} 停止了 ${node} 的 ${share}`, `${who} stopped ${share} on ${node}`],
      paused: [`${who} 暂停了全部分享`, `${who} paused everything`],
      resumed: [`${who} 恢复了全部分享`, `${who} resumed everything`],
      "visitor-invited": [`${who} 邀请 ${detail} 查看 ${share}`, `${who} invited ${detail} to ${share}`],
      "visitor-relinked": [`${who} 给 ${detail} 换了 ${share} 的链接`, `${who} made a new ${share} link for ${detail}`],
      "visitor-signed-out": [`${who} 让 ${detail} 在所有设备上退出了 ${share}`, `${who} signed ${detail} out of ${share} on every device`],
      "visitor-removed": [`${who} 收回了 ${detail} 对 ${share} 的访问`, `${who} removed ${detail} from ${share}`],
      "link-opened": [`${who} 打开了 ${share} 的链接（${detail}）`, `${who} opened the ${share} link (${detail})`],
      "link-refused": [`有人想用另一个浏览器打开 ${who} 的 ${share} 链接，已拦下（${detail}）`, `Blocked another browser from using ${who}'s ${share} link (${detail})`],
      "signed-in": [`${who} 登录后打开了 ${share}（${detail}）`, `${who} signed in to ${share} (${detail})`],
      "login-refused": [`${who} 想打开 ${share}，但不在名单里（${detail}）`, `${who} tried to open ${share} but is not on the list (${detail})`],
      "network-allowed": [`${who} 允许 ${node} 查看云端网络状态`, `${who} let ${node} see the state of the network`],
      "network-disallowed": [`${who} 不再允许 ${node} 查看云端网络状态`, `${who} stopped ${node} seeing the state of the network`],
      "public-allowed": [`${who} 允许 ${node} 公开网页`, `${who} let ${node} open pages to everyone`],
      "public-disallowed": [`${who} 不再允许 ${node} 公开网页`, `${who} no longer lets ${node} open pages to everyone`],
      "page-reported": [`有人举报了 ${node} 公开的 ${share}（${{ deceives: "假冒或骗取信息", illegal: "违法内容" }[detail] || "其他问题"}）`, `Someone reported ${node}'s public page ${share} (${{ deceives: "deceives people", illegal: "illegal content" }[detail] || "something else"})`],
      "page-public": [`${node} 把 ${share} 公开给所有人，到 ${clock(detail)}`, `${node} opened ${share} to everyone until ${clock(detail)}`],
      "page-private": [`${node} 不再公开 ${share}`, `${node} closed ${share} to everyone else`],
      visit: !who ? [`有人开始看公开的 ${share}`, `Someone started viewing the public ${share}`] : [`${who} 开始看 ${share}`, `${who} started viewing ${share}`],
      "too-many-events": [`${who} 产生的事件太多，一小时内不再记录`, `${who} caused too many events; not recording more this hour`],
      "signin-link": [`为 ${who} 生成了登录链接`, `Sign-in link created for ${who}`],
    }[event.action];
    return texts ? t(...texts) : `${who}: ${event.action}`;
  };

  const headline = (state, waiting, live) => {
    if (state.paused) return t("全部分享已暂停", "Everything is paused");
    if (waiting) return t(`${waiting} 个分享等你批准`, waiting === 1 ? "1 share needs your approval" : `${waiting} shares need your approval`);
    if (live) return t(`${live} 个分享正在开放`, live === 1 ? "1 share is open" : `${live} shares are open`);
    return t("现在没有开放任何东西", "Nothing is open right now");
  };

  const signedOut = () => root.replaceChildren(h("main", { className: "center" }, h("div", { className: "corner" }, Pillars.languageButton(() => view.redraw())),
    h("h1", {}, t("请用登录链接打开", "Open this page with a sign-in link")),
    h("p", {}, t("为了安全，这里没有密码。请让能操作接入点的人运行下面的命令，再打开它给出的链接。", "There is no password here. Ask someone who can run commands on the relay to run this, then open the link it prints.")),
    h("code", {}, "node-relay signin --name YOUR-NAME"), h("p", { className: "quiet small" }, t("链接 10 分钟内有效，只能用一次。登录保持 12 小时。", "The link works once within 10 minutes. You stay signed in for 12 hours."))));

  const draw = (state, problem) => {
    if (problem?.status === 401) return signedOut();
    if (!state) return root.replaceChildren(h("main", { className: "center" }, h("p", {}, problem ? Pillars.explain(problem) : t("正在读取…", "Loading…"))));
    now = new Date(state.now).getTime();
    canLogin = state.login;
    // Whoever connected a computer by account opens its pages, so those never wait for an operator.
    const shares = state.nodes.flatMap((node) => node.shares.filter((share) => !node.account || !["pending", "changed"].includes(share.state)).map((share) => ({ node, share })));
    const waiting = shares.filter(({ share }) => share.state === "pending" || share.state === "changed"), rest = shares.filter((item) => !waiting.includes(item));
    document.title = waiting.length ? `(${waiting.length}) Pillars` : "Pillars"; // visible while another tab is in front
    root.replaceChildren(
      h("header", { className: "band" }, h("div", { className: "inner" }, h("strong", {}, "Pillars"), h("span", {}, state.network),
        h("span", { className: "row push" }, h("span", { className: "small" }, state.operator), Pillars.languageButton(() => view.redraw()),
          h("button", { type: "button", className: "plain", onclick: () => act("signout") }, t("退出", "Sign out")),
          state.paused ? h("button", { type: "button", "data-key": "resume", onclick: () => act("resume", {}, t("已恢复", "Resumed")) }, t("恢复全部", "Resume all")) :
            h("button", { type: "button", "data-key": "pause", onclick: () => ask(t("暂停全部分享？", "Pause everything?"), t("所有连接立即断开。批准和访问名单会保留，随时可以恢复。", "Every connection closes at once. Approvals and lists of people are kept, so you can resume at any time."), t("全部暂停", "Pause all"), () => call("/api/pause")) }, t("暂停全部", "Pause all"))))),
      h("main", { className: "page" },
        problem && h("p", { className: "note warn", role: "status" }, t("暂时连不上，下面是最后一次读到的状态。", "Cannot connect right now. This is the last known state.")),
        h("h1", {}, headline(state, waiting.length, rest.filter(({ share }) => share.state === "approved").length)),
        h("div", { className: "columns" },
          h("div", {},
            waiting.length > 0 && h("ul", {}, waiting.map(({ node, share }) => shareView(node, share, state))),
            rest.length > 0 && h("section", {}, waiting.length > 0 && h("h2", {}, t("已批准", "Approved")), h("ul", {}, rest.map(({ node, share }) => shareView(node, share, state)))),
            !shares.length && h("div", { className: "empty" }, h("h2", {}, state.nodes.length ? t("等电脑主人选择要分享什么", "Waiting for an owner to choose what to share") : t("先邀请一台电脑", "Start by inviting a computer")),
              h("p", {}, state.nodes.length ? t("主人在自己电脑上选好服务后，请求会出现在这里，由你决定批不批准。", "When an owner picks a service on their computer, the request appears here for you to decide.") : t("对方接入后，选好要分享的服务，你批准了才会开放。双方任何一方都能随时停止。", "After joining, its owner picks a service, and it opens only when you approve. Either side can stop at any time.")),
              !state.nodes.length && h("button", { type: "button", className: "main", onclick: inviteComputer }, t("邀请一台电脑", "Invite a computer")))),
          h("aside", {},
            h("section", { className: "stack" }, h("h2", {}, t("电脑", "Computers")),
              h("ul", { className: "list" },
                state.nodes.map((node) => h("li", {}, h("span", {}, h("span", { className: "row" }, h("span", { className: node.online ? "dot on" : "dot" }), h("strong", {}, node.name)), h("span", { className: "quiet small" }, node.online ? [t("在线", "Online"), node.platform, node.account].filter(Boolean).join(" · ")  : [t("不在线", "Offline"), node.account].filter(Boolean).join(" · "))),
                  h("button", { type: "button", className: "plain", "data-key": `revoke-${node.name}`, onclick: () => ask(t(`移除 ${node.name}？`, `Remove ${node.name}?`), t("它会立即断开，所有批准作废。再次接入需要新的邀请。", "It is disconnected at once and all its approvals end. It needs a new invitation to return."), t("移除", "Remove"), () => call("/api/revoke", { node: node.name })) }, t("移除", "Remove")),
                  h("button", { type: "button", className: "plain", "data-key": `public-${node.name}`, onclick: () => node.mayPublish ? act("disallow-public", { node: node.name }, t("已关闭公开网页", "Public pages closed")) : ask(t(`允许 ${node.name} 公开网页？`, `Let ${node.name} open pages to everyone?`), t("电脑主人可以把网页开放给任何人，每次最长 7 天。首次打开的人会先看到提示。随时可以收回，收回后公开的网页立即关闭。", "Its owner can open web pages to anyone, for up to 7 days at a time. New visitors see a notice first. You can take this back at any time, which closes the public pages at once."), t("允许", "Allow"), () => call("/api/allow-public", { node: node.name })) }, node.mayPublish ? t("禁止公开", "Forbid public pages") : t("允许公开", "Allow public pages")),
                  node.account && h("button", { type: "button", className: "plain", "data-key": `block-${node.name}`, onclick: () => ask(t(`禁止账户 ${node.account}？`, `Block ${node.account}?`), t("这个账户接入的所有电脑立即断开并移除，以后也不能再接入。", "Every computer this account connected is removed at once, and it cannot connect again."), t("禁止", "Block"), () => call("/api/block-account", { email: node.account })) }, t("禁止账户", "Block account")))),
                state.invites.map((invite) => h("li", {}, h("span", {}, h("strong", {}, invite.node), h("br"), h("span", { className: "quiet small" }, t("邀请还没使用，", "Invited, "), left(invite.expiresAt, now))),
                  h("button", { type: "button", className: "plain", "data-key": `uninvite-${invite.node}`, onclick: () => act("revoke", { node: invite.node }, t("邀请已取消", "Invitation cancelled")) }, t("取消", "Cancel"))))),
              h("button", { type: "button", "data-key": "invite", onclick: inviteComputer }, t("邀请一台电脑", "Invite a computer"))),
            h("section", { className: "stack" }, h("h2", {}, t("最近发生的事", "Recent activity")),
              h("ul", { className: "log" }, state.activity.slice(0, allActivity ? 200 : 8).map((event) => h("li", {}, sentence(event), h("time", { dateTime: event.at, title: clock(event.at) }, ago(event.at, now))))),
              state.activity.length > 8 && h("button", { type: "button", className: "plain", "data-key": "activity", onclick: () => { allActivity = !allActivity; view.redraw(); } }, allActivity ? t("收起", "Show less") : t(`查看全部 ${state.activity.length} 条`, `Show all ${state.activity.length}`)))))));
  };

  const load = async () => {
    const [state, activity] = await Promise.all([call("/api/state"), call("/api/activity")]);
    await Promise.all([...open].map((id) => { const slash = id.indexOf("/"); return loadRequests(id.slice(0, slash), id.slice(slash + 1)); }));
    return { ...state, activity, requests: [...open].map((id) => requests.get(id)?.[0]?.at) };
  };
  view = Pillars.watch(root, load, draw, 2500);
  return view;
};
if (document.querySelector("#app")?.dataset.page === "console") Pillars.signIn().then(() => Pillars.console(document.querySelector("#app")));
