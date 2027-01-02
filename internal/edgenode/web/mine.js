// An owner's computers, mostly seen on a phone. It can give out links and close
// things, but it never offers a new service: that is decided on the computer.
"use strict";
{
  const { h, t, dialog, ago, left } = Pillars;
  const root = document.querySelector("#app"), site = Pillars.site, call = site ? site.call : (action, body) => Pillars.call(`/.pillars/mine/${action}`, body);
  // site is set where a website shows this page for a network elsewhere.
  let arrived = root.dataset.state, view;
  const run = async (action, body, done) => { await call(action, body); Pillars.toast(done); view.refresh(); };
  const names = { darwin: "Mac", windows: "Windows", linux: "Linux" };
  const systemOf = (computer) => names[(computer.platform || "").split("/")[0]] || "";

  const signIn = async () => {
    try { location.assign((await call("login")).address); } catch (error) { Pillars.toast(Pillars.explain(error)); }
  };
  const giveLink = async (node, share, button) => {
    button.disabled = true;
    try {
      const { link } = await call("link", { node, share });
      const field = h("textarea", { readOnly: true, rows: 3, "aria-label": t("链接", "Link") }, link.link);
      view.refresh();
      dialog({ title: t("把链接发给一个人", "Send this link to one person"),
        body: [h("p", {}, t("第一个打开它的浏览器会被记住，所以每个人要一条新的，你自己也不要先打开。最长 7 天有效。", "The first browser that opens it is remembered, so make one for each person and do not open it yourself. It lasts up to 7 days.")), field],
        action: navigator.share ? t("发送", "Send") : t("复制链接", "Copy link"),
        submit: async () => {
          if (!navigator.share) return Pillars.copy(link.link, field);
          // Closing the phone's own menu is not a problem to report.
          try { await navigator.share({ url: link.link }); } catch (error) { if (error.name !== "AbortError") await Pillars.copy(link.link, field); }
        } });
    } catch (error) { Pillars.toast(Pillars.explain(error)); }
    button.disabled = false;
  };
  const confirm = (title, text, action, submit) => dialog({ title, body: h("p", {}, text), action, kind: "ask", submit });

  const serviceView = (computer, share) => {
    const here = { node: computer.name, share: share.name }, key = `${computer.name}-${share.name}`, watching = share.people.filter((person) => person.state === "watching").length;
    const summary = !share.offered && computer.online ? t("电脑上已停止分享", "No longer shared on the computer") : share.public ? t("任何人都能打开", "Anyone can open it") : !share.open ? t("还没有人能打开", "Nobody can open it yet") :
      watching ? t(`${watching} 人正在看`, `${watching} watching now`) : t(`${share.people.length} 人可以打开，现在没有人在看`, `${share.people.length} can open it, nobody is watching`);
    return h("li", { className: "service" },
      h("div", {}, h("h3", {}, share.name), h("p", { className: "quiet small" }, [summary, share.open && share.expiresAt && left(share.expiresAt, Date.now())].filter(Boolean).join(" · "))),
      share.down && h("p", { className: "note warn" }, t("这个服务没有运行，对方现在打不开。", "This service is not running, so others cannot open it.")),
      share.public && h("p", { className: "note warn" }, t("这个页面是公开的，", "This page is public, "), left(share.public.until, Date.now())),
      share.people.length > 0 && h("ul", { className: "people" }, share.people.map((person) => h("li", {}, h("span", { className: person.state === "watching" ? "dot on" : "dot" }),
        h("span", {}, h("b", {}, person.name), h("span", { className: "quiet small" }, person.state === "watching" ? t("正在看", "watching now") : person.lastSeen ? t(`${ago(person.lastSeen, Date.now())}看过`, `seen ${ago(person.lastSeen, Date.now())}`) : t("还没打开", "has not opened it"))),
        h("button", { type: "button", className: "plain", "data-key": `person-${person.id}`, "aria-label": t(`移除 ${person.name}`, `Remove ${person.name}`), onclick: () => confirm(t(`移除 ${person.name}？`, `Remove ${person.name}?`), t("对方会立刻看不到这个页面，链接也会失效。", "They lose the page at once, and their link stops working."), t("移除", "Remove"), () => run("remove-person", { ...here, person: person.id }, t("已移除", "Removed"))) }, t("移除", "Remove"))))),
      h("div", { className: "row" },
        share.offered && h("button", { type: "button", className: "main", "data-key": `link-${key}`, onclick: (event) => giveLink(computer.name, share.name, event.currentTarget) }, t("给一个人生成链接", "Link for one person")),
        share.public && h("button", { type: "button", "data-key": `private-${key}`, onclick: () => confirm(t("不再公开？", "Stop making it public?"), t("只有拿到个人链接的人还能打开。", "Only people with a personal link can still open it."), t("停止公开", "Stop"), () => run("private", here, t("已停止公开", "No longer public"))) }, t("停止公开", "Stop public access")),
        share.open && h("button", { type: "button", "data-key": `close-${key}`, onclick: () => confirm(t(`谁都不能再看 ${share.name}？`, `Close ${share.name} for everyone?`), t("所有链接立刻失效，正在看的人也会断开。以后可以重新生成链接。", "Every link stops working and people watching are cut off. You can make new links later."), t("全部停止", "Close"), () => run("close", here, t("已全部停止", "Closed for everyone"))) }, t("停止所有人访问", "Close for everyone"))));
  };
  const computerView = (computer) => h("section", { className: "card" },
    h("h2", {}, h("span", { className: computer.online ? "dot on" : "dot" }), computer.name),
    h("p", { className: "quiet small" }, [systemOf(computer), computer.online ? t("在线", "Online") : t("不在线，别人现在打不开它分享的内容", "Offline, so nobody can open what it shares")].filter(Boolean).join(" · ")),
    computer.shares.length ? h("ul", { className: "stack" }, computer.shares.map((share) => serviceView(computer, share))) : computer.online && h("p", {}, t("没有分享任何东西。要分享，请在那台电脑上选择服务。", "Nothing is shared. To share something, choose it on that computer.")),
    h("button", { type: "button", className: "plain", "data-key": `remove-${computer.name}`, onclick: () => confirm(t(`移除 ${computer.name}？`, `Remove ${computer.name}?`), t("适合电脑丢失或不再使用的情况。它会立刻断开，全部链接失效。再次接入需要在那台电脑上重新登录。", "For a computer that is lost or no longer used. It is disconnected at once and every link stops working. To return, sign in on that computer again."), t("移除电脑", "Remove computer"), () => run("remove-computer", { node: computer.name }, t("已移除", "Removed"))) }, t("移除这台电脑", "Remove this computer")));

  const signedOut = () => {
    const [title, text] = { failed: [t("登录没有完成", "Sign-in did not finish"), t("请再试一次。", "Please try again.")], taken: [t("这个邮箱已经属于另一个账户", "This email address belongs to another account"), t("请联系网络管理员。", "Ask the network operator.")], unverified: [t("这个邮箱还没有验证", "This email address is not verified"), t("请先在账户里完成邮箱验证，再回来登录。", "Verify it in your account, then sign in again.")] }[site ? site.arrived() : arrived] ||
      [t("我的 Pillars", "My Pillars"), t("看看你的电脑在不在线、谁正在看，给别人发链接，或者随时停止访问。", "See whether your computers are online and who is viewing, send links, or stop access at any time.")];
    return h("main", { className: "center" }, h("div", { className: "corner row" }, site && h("a", { href: site.home() }, t("返回网站", "Back to the website")), Pillars.languageButton(() => view.redraw())), h("h1", {}, title), h("p", {}, text),
      site ? [site.farewell(), site.chooser(() => view.redraw())] : [h("button", { type: "button", className: "main", "data-key": "signin", onclick: signIn }, t("用账户登录", "Sign in")),
        h("a", { href: "/.pillars/device" }, t("输入电脑上显示的代码", "Enter a code shown on a computer"))]);
  };
  const draw = (state, problem) => {
    // state may still be the last one seen when somebody signs out.
    if (problem?.status === 401 || (state && site && !site.network())) return root.replaceChildren(signedOut());
    if (!state) return root.replaceChildren(h("main", { className: "center" }, h("p", {}, problem ? Pillars.explain(problem) : t("正在读取…", "Loading…"))));
    const watching = state.computers.flatMap((computer) => computer.shares).flatMap((share) => share.people).filter((person) => person.state === "watching").length;
    const head = h("header", { className: "band" }, h("div", { className: "inner" }, h("strong", {}, site ? h("a", { href: site.home() }, "Pillars") : "Pillars"), h("span", { className: "row push" }, Pillars.languageButton(() => view.redraw()),
        h("button", { type: "button", "data-key": "signout", onclick: async () => { arrived = ""; await call("signout").catch(() => {}); await view.refresh(); view.redraw(); } }, t("退出登录", "Sign out")))));
    const body = h("main", { className: "page narrow" }, h("div", { className: "stack" },
        h("h1", {}, watching ? t(`${watching} 人正在看你分享的内容`, watching === 1 ? "1 person is viewing what you share" : `${watching} people are viewing what you share`) :
          state.computers.length ? t("现在没有人在看", "Nobody is viewing now") : t("已登录，还没有电脑", "You are signed in, with no computers yet")),
        h("p", { className: "quiet small" }, t(`${state.account}${site ? ` · ${new URL(site.network()).host}` : ""} · 已接入 ${state.computers.length} 台，最多 ${state.limit} 台`, `${state.account}${site ? ` · ${new URL(site.network()).host}` : ""} · ${state.computers.length} of ${state.limit} computers connected`)),
        problem && h("p", { className: "note warn", role: "alert" }, t("暂时连不上，下面可能不是最新情况。", "Cannot reach the network. What you see may be out of date.")),
        state.computers.map(computerView),
        !state.computers.length && h("div", { className: "empty" }, h("h2", {}, t("接入第一台电脑", "Connect your first computer")),
          h("ol", {}, h("li", {}, t("在要分享内容的电脑上安装 Pillars。", "Install Pillars on the computer you want to share from."), site?.download() && [" ", h("a", { href: site.download() }, t("下载", "Download"))]),
            h("li", {}, t(`打开它，用同一个账户（${state.account}）登录。`, `Open it and sign in with the same account (${state.account}).`)),
            h("li", {}, t("选择要分享的网页服务。电脑会自动出现在这里。", "Choose the web page to share. The computer appears here by itself.")))),
        h("a", { href: `${site ? site.network() : ""}/.pillars/device` }, t("输入电脑上显示的代码", "Enter a code shown on a computer"))));
    if (site?.stage.isConnected) { root.firstChild.replaceWith(head); root.lastChild.replaceWith(body); } else root.replaceChildren(...[head, site?.stage, body].filter(Boolean));
  };
  if (!site && location.pathname !== "/.pillars/mine") history.replaceState(null, "", "/.pillars/mine");
  view = Pillars.watch(root, () => call("state"), draw, 5000);
  // Take the computers off the screen at once, not at the next answer.
  site?.watch((session) => {
    if (!session) { for (const box of document.querySelectorAll("dialog")) box.close(); view.redraw(); }
    view.refresh();
  });
}
