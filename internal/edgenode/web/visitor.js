// What a named visitor sees before the shared page opens, or instead of it.
"use strict";
Pillars.visitor = (root, { secret, enter, because }) => {
  const { h, t, call } = Pillars;
  let shown = {}, timer, looked = false;
  const draw = () => {
    const { state, name, node, share, invitedBy, expiresAt, trouble } = shown;
    const until = expiresAt && Pillars.clock(expiresAt);
    const [title, text] = {
      loading: [t("正在读取…", "Loading…")],
      invited: [t(`${name}，你好`, `Hello, ${name}`), t(`${invitedBy === "command line" ? "网络管理员" : invitedBy} 邀请你查看 ${share}，它运行在 ${node} 这台电脑上，${until} 前都能打开。`, `${invitedBy === "command line" ? "The network operator" : invitedBy} invites you to ${share}, which runs on the computer ${node}. You can open it until ${until}.`)],
      used: [t("这个链接已经在另一个浏览器打开过", "This link was already opened in another browser"), t(`每条链接只认第一个浏览器。如果是你换了设备，请让 ${invitedBy === "command line" ? "管理员" : invitedBy || "邀请你的人"} 换一条新链接。如果不是你打开的，也请告诉对方。`, `Each link stays with the first browser. If you changed device, ask ${invitedBy === "command line" ? "the operator" : invitedBy || "the person who invited you"} for a new link. If it was not you, tell them too.`)],
      closed: [t("这里打不开", "This page is not available to you"), t("可能是分享已经结束、你的访问被收回，或者需要用邀请链接打开。请联系邀请你的人。", "The sharing may have ended, your access may have been removed, or you need an invitation link. Contact the person who invited you.")],
      paused: [t("分享暂停了", "Sharing is paused"), t("管理员暂时关闭了访问。恢复后，这个页面会自动打开。", "The operator closed access for now. This page opens by itself when it resumes.")],
      offline: [t(`${node} 现在不在线`, `${node} is offline`), t("那台电脑可能睡眠或断网了。连上后，这个页面会自动打开。", "That computer may be asleep or disconnected. This page opens by itself when it returns.")],
      withdrawn: [t("对方停止了分享", "The owner stopped sharing"), t(`${node} 的主人关闭了 ${share}。重新分享后，这个页面会自动打开。`, `The owner of ${node} closed ${share}. This page opens by itself if they share it again.`)],
      "not-running": [t(`${share} 还没有运行`, `${share} is not running`), t(`${node} 在线，但上面的程序没有启动。你可以提醒对方，启动后这个页面会自动打开。`, `${node} is online but the program on it is not started. You can remind its owner. This page opens by itself when it runs.`)],
      ready: [t("正在打开…", "Opening…")],
      "not-a-page": [t(`${share} 不是网页`, `${share} is not a web page`), t("那个地址有程序在运行，但它没有返回网页。请告诉邀请你的人检查端口。", "A program answers there, but not with a web page. Ask the person who invited you to check the port.")],
    }[state] || [t("暂时打不开", "Cannot open this right now"), t("请稍后刷新。", "Reload in a moment.")];
    root.replaceChildren(h("main", { className: "center" }, h("div", { className: "corner" }, Pillars.languageButton(draw)),
      h("h1", {}, title), text && h("p", {}, text),
      state === "invited" && h("button", { type: "button", className: "main", onclick: spend }, t(`打开 ${share}`, `Open ${share}`)),
      state === "invited" && h("p", { className: "quiet small" }, t("打开后，这条链接只在这个浏览器有效。电脑主人和管理员能看到你的名字、打开了哪些页面和时间。", "After that, the link works only in this browser. The computer's owner and the operator can see your name, which pages you open and when.")),
      trouble && h("p", { className: "note warn", role: "alert" }, t("没有成功，请再试一次。", "That did not work. Try again."))));
  };
  const show = (next) => { shown = next; draw(); };
  const spend = async () => {
    try { const next = await call("/.pillars/open", { secret }); if (next.state === "open") enter(); else show(next); } catch { show({ ...shown, trouble: true }); }
  };
  const check = async () => {
    clearTimeout(timer);
    try {
      const next = secret ? await call("/.pillars/look", { secret }) : await Pillars.visitorState();
      if (next.state === "open") return enter();
      // Reloading cannot help when the program answers with something else.
      if (next.state === "ready" && because !== "not-a-page" && looked) return enter();
      looked = true; // wait once before reloading, whatever the reason was
      show(next.state === "ready" ? { ...next, state: because || "offline" } : next);
    } catch { show({ state: "unknown" }); }
    if (!secret && shown.state !== "closed") timer = setTimeout(check, 4000);
  };
  show({ state: "loading" });
  check();
  return { check };
};
Pillars.visitorState = async () => (await fetch("/.pillars/state")).json();
if (document.querySelector("#app")?.dataset.page === "visitor") {
  const entering = location.pathname === "/.pillars/enter";
  const secret = entering ? location.hash.slice(1) : "";
  if (secret) history.replaceState(null, "", location.pathname);
  Pillars.visitor(document.querySelector("#app"), { secret, because: document.querySelector("#app").dataset.state, enter: () => (entering ? location.replace("/") : location.reload()) });
}
