// The page of the person whose computer it is.
"use strict";
Pillars.panel = (root) => {
  const { h, t, call, dialog, latch, wire, ago, left } = Pillars;
  let view;
  const act = async (action, body, done) => {
    try { await call(`/api/${action}`, body); if (done) Pillars.toast(done); } catch (error) { Pillars.toast(Pillars.explain(error)); }
    view.refresh();
  };
  const add = () => {
    const risk = h("div", { className: "stack", hidden: true },
      h("label", { className: "choice" }, h("input", { type: "checkbox", name: "lan" }), h("span", {}, t("这是局域网里的另一台设备，它的主人同意分享", "This is another device on my network, and its owner agrees"))),
      h("label", { className: "choice" }, h("input", { type: "checkbox", name: "sensitive" }), h("span", {}, t("这是远程控制服务，我想让别人控制这台电脑", "This is remote control, and I want others to control this computer"))));
    dialog({
      title: t("分享这台电脑上的一个服务", "Share a service on this computer"),
      body: [
        h("label", {}, t("端口或地址", "Port or address"), h("input", { type: "text", name: "target", required: true, autofocus: true, placeholder: "3000", autocomplete: "off", inputMode: "text" }), h("small", {}, t("例如你在浏览器里打开 localhost:3000，就填 3000。", "If you open localhost:3000 in your browser, enter 3000."))),
        h("label", {}, t("名称", "Name"), h("input", { type: "text", name: "name", required: true, placeholder: "web", maxLength: 40, autocomplete: "off", autocapitalize: "none" }), h("small", {}, t("小写字母、数字和连字符，对方会看到。", "Lowercase letters, digits and hyphens. Others will see it."))),
        h("p", { className: "quiet small" }, t("对方还不能打开，要先由你给出链接或由管理员批准。很多开发中的服务没有登录，能打开的人就能使用全部功能。", "Nobody can open it until you give out a link or the operator approves. Many services under development have no login, so whoever opens it can use all of it.")),
        risk],
      action: t("请求分享", "Ask to share"),
      submit: async (form) => {
        try { await call("/api/share", { name: form.get("name").trim(), target: form.get("target").trim(), allowLan: Boolean(form.get("lan")), confirmSensitive: Boolean(form.get("sensitive")) }); } catch (error) { if (/--allow-lan|--confirm-sensitive/.test(error.message)) risk.hidden = false; throw error; }
        view.refresh();
      },
    });
  };
  const shareView = (share, state) => {
    const status = (state.status.shares || []).find((item) => item.name === share.name) || {}, connected = state.status.state === "connected";
    const approved = status.state === "approved", people = status.people || [], down = (state.down || []).includes(share.name), watching = people.filter((person) => person.watching).length;
    return h("li", { className: "share" },
      h("div", { className: "link" },
        h("div", { className: "end" }, h("strong", {}, share.name), h("code", {}, share.target)),
        wire(connected), latch("shut", t("你同意", "You agreed")),
        wire(connected && approved), latch(approved ? "shut" : "open", state.account ? (approved ? t("你开放了链接", "You gave out links") : t("还没有链接", "No links yet")) : approved ? t("管理员批准", "Operator approved") : t("等管理员批准", "Waiting for operator")),
        wire(connected && approved && !down),
        h("div", { className: "end" }, h("strong", { className: approved ? "" : "quiet" }, !approved ? t("还没有人能用", "Nobody yet") : status.access === "people" ? (watching ? t(`${watching} 人正在看`, `${watching} watching`) : t(`${people.length} 人可访问`, people.length === 1 ? "1 person" : `${people.length} people`)) : t("网络里的程序", "Network programs")), approved && h("span", { className: "quiet small" }, left(status.expiresAt, Date.now())))),
      down && h("p", { className: "note warn" }, t("这个服务没有运行，对方现在打不开。", "This service is not running, so others cannot open it.")),
      people.length > 0 && h("ul", { className: "people" }, people.map((person) => h("li", {}, h("span", { className: person.watching ? "dot on" : "dot" }), h("span", {}, h("b", {}, person.name), h("span", { className: "quiet small" }, person.watching ? t("正在看", "watching now") : person.lastSeen ? t(`${ago(person.lastSeen, Date.now())}看过`, `seen ${ago(person.lastSeen, Date.now())}`) : t("还没打开", "has not opened it")))))),
      h("div", { className: "row" }, state.account && h("button", { type: "button", className: "main", "data-key": `link-${share.name}`, onclick: () => link(share) }, t("给一个人生成链接", "Link for one person")),
        state.account && approved && h("button", { type: "button", "data-key": `unlink-${share.name}`, onclick: () => act("unlink", { name: share.name }, t("所有链接已收回", "Every link is taken back")) }, t("收回所有链接", "Take back all links")),
        h("button", { type: "button", "data-key": `stop-${share.name}`, onclick: () => act("unshare", { name: share.name }, t(`${share.name} 已停止分享`, `${share.name} is no longer shared`)) }, t("停止分享", "Stop sharing"))));
  };
  const signInForm = (state) => state.signingIn ? h("div", { className: "stack" }, h("p", {}, t("请在浏览器里完成登录，完成后这里会自动更新。", "Finish signing in in your browser. This page updates by itself.")), h("div", {}, h("button", { type: "button", "data-key": "cancel", onclick: () => act("cancel") }, t("取消", "Cancel")))) :
    h("div", { className: "stack" }, h("p", {}, t("用账户登录就能接入。在你选出服务之前，对方看不到也连不上这台电脑。", "Sign in with an account to connect. Nobody can see or reach this computer until you pick a service.")), h("div", {}, h("button", { type: "button", className: "main", "data-key": "signin", onclick: () => act("signin") }, t("用账户登录", "Sign in"))),
      h("details", {}, h("summary", {}, t("我有邀请码", "I have an invitation code")), joinForm()));
  const link = async (share) => {
    try {
      const person = await call("/api/link", { name: share.name });
      const field = h("textarea", { readOnly: true, rows: 3, "aria-label": t("链接", "Link") }, person.link);
      view.refresh();
      dialog({ title: t("把链接发给一个人", "Send this link to one person"), body: [h("p", {}, t("第一个打开它的浏览器会被记住，所以每个人要一条新的。最长 7 天有效。", "The first browser that opens it is remembered, so make one for each person. It lasts up to 7 days.")), field], action: t("复制链接", "Copy link"), submit: async () => { Pillars.copy(person.link, field); } });
    } catch (error) { Pillars.toast(Pillars.explain(error)); }
  };
  const joinForm = () => {
    const problem = h("p", { className: "note warn", role: "alert", hidden: true }), button = h("button", { type: "submit", className: "main" }, t("接入", "Join"));
    return h("form", { className: "stack narrow", onsubmit: async (event) => {
      event.preventDefault();
      button.disabled = true;
      problem.hidden = true;
      try { await call("/api/join", { code: new FormData(event.target).get("code") }); } catch (error) { problem.textContent = Pillars.explain(error); problem.hidden = false; }
      button.disabled = false;
      view.refresh();
    } }, h("p", {}, t("接入后，对方看不到也连不上你电脑里的任何东西，直到你自己选出要分享的服务。", "After joining, nobody can see or reach anything on this computer until you pick a service to share.")),
    h("label", {}, t("邀请码", "Invitation code"), h("textarea", { name: "code", required: true, placeholder: "amn1.…", spellcheck: false, "data-key": "code" }), h("small", {}, t("请确认邀请码来自你认识的人。", "Check that the code comes from someone you know."))), problem, h("div", {}, button));
  };
  const draw = (state, problem) => {
    if (problem?.status === 401) return root.replaceChildren(h("main", { className: "center" }, h("div", { className: "corner" }, Pillars.languageButton(() => view.redraw())), h("h1", {}, t("请重新打开这个页面", "Open this page again")), h("p", {}, t("为了安全，每次都从命令打开：", "For safety, open it with the command each time:")), h("code", {}, "among-node panel")));
    if (!state) return root.replaceChildren(h("main", { className: "center" }, h("p", {}, problem ? t("程序已经关闭。", "The program has stopped.") : t("正在读取…", "Loading…"))));
    const status = state.status.state, connected = status === "connected", watching = (state.status.shares || []).flatMap((share) => share.people || []).filter((person) => person.watching).length;
    const title = problem ? t("程序已经关闭，分享已停止", "The program has stopped, so nothing is shared") : !state.joined ? t("把这台电脑接入网络", "Connect this computer") : status === "removed" ? t("管理员移除了这台电脑", "The operator removed this computer") : !connected ? (status === "connecting" ? t("正在连接…", "Connecting…") : t("已断开，没有分享任何东西", "Disconnected. Nothing is shared")) :
      watching ? t(`${watching} 人正在看你分享的内容`, watching === 1 ? "1 person is viewing what you share" : `${watching} people are viewing what you share`) : state.shares.length ? t("已连接，现在没有人在看", "Connected. Nobody is viewing now") : t("已连接，没有分享任何东西", "Connected. Nothing is shared");
    // A half-typed invitation code must survive a redraw.
    const typed = root.querySelector("textarea")?.value;
    root.replaceChildren(
      h("header", { className: "band" }, h("div", { className: "inner" }, h("strong", {}, "Pillars"), state.joined && h("span", {}, [state.node, state.account].filter(Boolean).join(" · ")), h("span", { className: "row push" }, Pillars.languageButton(() => view.redraw()),
        state.joined && !problem && status !== "removed" && (connected || status === "connecting" ? h("button", { type: "button", "data-key": "stop", onclick: () => act("stop", {}, t("正在断开", "Disconnecting")) }, t("全部断开", "Disconnect")) : h("button", { type: "button", "data-key": "start", onclick: () => act("start") }, t("连接", "Connect")))))),
      h("main", { className: "page narrow" }, h("div", { className: "stack" }, h("h1", {}, title),
        state.failure && h("p", { className: "note warn" }, state.failure),
        !state.joined ? signInForm(state) : status === "removed" ? h("div", { className: "stack" }, h("p", {}, t("要再次接入，请先清除旧的身份，再向管理员要新的邀请码。", "To join again, clear the old identity first, then ask the operator for a new code.")), h("div", {}, h("button", { type: "button", className: "main", onclick: () => act("leave") }, t("清除旧身份", "Clear old identity")))) : [
          connected && /^https?:/.test(state.status.endpoint || "") && h("p", { className: "note" }, t("你所在的网络拦截了直连，已自动改走网页通道。功能一样，可能会慢一些。", "This network blocks direct connections, so web traffic is used instead. Everything works, perhaps more slowly.")),
          !state.account && h("p", { className: "quiet" }, t("两把锁都扣上，对方才能打开。你随时可以松开自己这一把。", "Others can open a service only while both latches are closed. You can release yours at any time.")),
          h("ul", {}, state.shares.map((share) => shareView(share, state))),
          h("div", { className: "row" }, h("button", { type: "button", className: "main", "data-key": "add", onclick: add }, t("分享一个服务", "Share a service")),
            h("button", { type: "button", className: "plain", "data-key": "leave", onclick: () => dialog({ title: t("永久退出这个网络？", "Leave this network for good?"), body: h("p", {}, t("会删除这台电脑的身份和分享列表。再次接入需要重新登录或新的邀请码。", "This deletes the computer's identity and its list of shares. To return, sign in again or use a new invitation.")), action: t("退出", "Leave"), kind: "ask", submit: async () => { await call("/api/leave"); view.refresh(); } }) }, t("永久退出", "Leave for good"))),
          h("p", { className: "quiet small" }, t("这个程序关闭后，分享就会停止。", "Sharing stops when this program closes."))])));
    if (typed && root.querySelector("textarea")) root.querySelector("textarea").value = typed;
  };
  view = Pillars.watch(root, () => call("/api/state"), draw, 1500);
  return view;
};
if (document.querySelector("#app")?.dataset.page === "panel") Pillars.signIn().then(() => Pillars.panel(document.querySelector("#app")));
