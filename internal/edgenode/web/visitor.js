// What a named visitor sees before the shared page opens, or instead of it.
"use strict";
Pillars.visitor = (root, { secret, enter, because }) => {
  const { h, t, call } = Pillars;
  let shown = {}, timer, looked = false;
  const draw = () => {
    const { state, name, node, share, invitedBy, expiresAt, trouble, backup } = shown;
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
      "sign-in": [t("请先登录", "Sign in to continue"), t("请用收到邀请的那个邮箱登录。电脑主人和管理员能看到你的名字、打开了哪些页面和时间。", "Use the account with the email address that was invited. The computer's owner and the operator can see your name, which pages you open and when.")],
      refused: [t("这个账号不在名单里", "This account is not on the list"), t("登录成功了，但邀请用的是另一个邮箱。请换一个账号，或者请邀请你的人加上这个邮箱。", "You signed in, but the invitation is for another email address. Use another account, or ask the person who invited you to add this one.")],
      unverified: [t("这个邮箱还没有验证", "This email address is not verified"), t("你的账号系统没有确认这个邮箱属于你。请先在那里完成邮箱验证，再回来登录。", "Your account provider has not confirmed that this address is yours. Verify it there, then sign in again.")],
      failed: [t("登录没有完成", "Sign-in did not finish"), t("请再试一次。如果一直不行，请告诉邀请你的人。", "Try again. If it keeps failing, tell the person who invited you.")],
      "connect-failed": [t("登录没有完成", "Sign-in did not finish"), t("请关闭这个页面，回到电脑上的 Pillars 重新登录。", "Close this page and sign in again from Pillars on your computer.")],
      notice: [t("先看一眼再打开", "Before you open this page"), t(`这个网页运行在别人的电脑 ${node} 上，内容由对方负责，Pillars 没有检查过。不要在里面输入其他网站的密码、验证码或银行卡号。`, `This page runs on someone's own computer, ${node}. They are responsible for it and Pillars has not checked it. Do not enter passwords or codes for other sites, or card numbers.`)],
      report: [t("举报这个网页", "Report this page"), t("哪里有问题？举报会发给网络管理员，不记录你是谁。", "What is wrong with it? The network operator gets the report. Nothing about you is recorded.")],
      reported: [t("已收到举报", "Report received"), t("谢谢。管理员会查看这个网页。你可以关闭这里了。", "Thank you. The operator will look at this page. You can close this window.")],
      ready: [t("正在打开…", "Opening…")],
      "not-a-page": [t(`${share} 不是网页`, `${share} is not a web page`), t("那个地址有程序在运行，但它没有返回网页。请告诉邀请你的人检查端口。", "A program answers there, but not with a web page. Ask the person who invited you to check the port.")],
    }[state] || [t("暂时打不开", "Cannot open this right now"), t("请稍后刷新。", "Reload in a moment.")];
    root.replaceChildren(h("main", { className: "center" }, h("div", { className: "corner" }, Pillars.languageButton(draw)),
      h("h1", {}, title), text && h("p", {}, text),
      state === "invited" && h("button", { type: "button", className: "main", onclick: spend }, t(`打开 ${share}`, `Open ${share}`)),
      state === "notice" && h("button", { type: "button", className: "main", onclick: agree }, t("知道了，打开", "I understand, open it")),
      state === "notice" && h("button", { type: "button", onclick: () => show({ state: "report" }) }, t("举报这个网页", "Report this page")),
      state === "report" && [["deceives", t("假冒别人，或骗取密码和钱", "It deceives people or asks for passwords or money")], ["illegal", t("内容违法", "Its content is illegal")], ["other", t("其他问题", "Something else")]].map(([reason, words]) => h("button", { type: "button", onclick: () => report(reason) }, words)),
      state === "invited" && h("p", { className: "quiet small" }, t("打开后，这条链接只在这个浏览器有效。电脑主人和管理员能看到你的名字、打开了哪些页面和时间。", "After that, the link works only in this browser. The computer's owner and the operator can see your name, which pages you open and when.")),
      ["sign-in", "refused", "unverified", "failed"].includes(state) && h("button", { type: "button", className: "main", onclick: () => Pillars.visitorLogin(state !== "sign-in") }, state === "sign-in" ? t("登录", "Sign in") : t("重新登录", "Sign in again")),
      backup && ["sign-in", "refused", "unverified", "failed"].includes(state) && h("button", { type: "button", onclick: () => Pillars.visitorLogin(state !== "sign-in", true) }, t("用备用方式登录", "Use the backup sign-in")),
      trouble && h("p", { className: "note warn", role: "alert" }, t("没有成功，请再试一次。", "That did not work. Try again."))));
  };
  const show = (next) => { shown = next; draw(); };
  const spend = async () => {
    try { const next = await call("/.pillars/open", { secret }); if (next.state === "open") enter(); else show(next); } catch { show({ ...shown, trouble: true }); }
  };
  const agree = async () => {
    try { await call("/.pillars/seen", {}); enter(); } catch { show({ ...shown, trouble: true }); }
  };
  const report = async (reason) => {
    try { show(await call("/.pillars/report", { reason })); } catch { show({ ...shown, trouble: true }); }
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
    if (!secret && !["closed", "sign-in", "notice"].includes(shown.state)) timer = setTimeout(check, 4000);
  };
  if (["connect-failed", "report"].includes(because)) show({ state: because });
  else if (["refused", "unverified", "failed"].includes(because)) {
    show({ state: because });
    Pillars.visitorState().then(({ backup }) => backup && show({ state: because, backup })).catch(() => {});
  }
  else { show({ state: "loading" }); check(); }
  return { check };
};
Pillars.visitorLogin = (again, backup) => location.assign(`/.pillars/login?${[again && "switch", backup && "backup"].filter(Boolean).join("&")}`);
Pillars.visitorState = async () => (await fetch("/.pillars/state")).json();
if (document.querySelector("#app")?.dataset.page === "visitor") {
  const entering = location.pathname === "/.pillars/enter";
  const secret = entering ? location.hash.slice(1) : "";
  if (secret) history.replaceState(null, "", location.pathname);
  Pillars.visitor(document.querySelector("#app"), { secret, because: (entering && new URLSearchParams(location.search).get("login")) || document.querySelector("#app").dataset.state, enter: () => (entering ? location.replace("/") : location.reload()) });
}
