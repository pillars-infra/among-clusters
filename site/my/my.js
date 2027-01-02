// Lets a website show "My Pillars" for any network. The website is only files and
// learns nothing: this page talks to the network its visitor names, and that network
// signs them in with its own provider. What the page keeps stays in this browser:
// the address, and the session as session.js says.
"use strict";
{
  const { h, t } = Pillars;
  const page = location.origin + location.pathname.replace(/index\.html$/, "");
  const read = (store, key) => { try { return JSON.parse(store.getItem(key)); } catch { return null; } };
  const write = (store, key, value) => { try { if (value) store.setItem(key, JSON.stringify(value)); else store.removeItem(key); } catch { /* private window */ } };
  const base64url = (bytes) => btoa(String.fromCharCode(...bytes)).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
  const random = () => base64url(crypto.getRandomValues(new Uint8Array(32)));
  const told = (zh, en, status) => Object.assign(new Error(t(zh, en)), { status });

  let arrived = "", problem = "", busy = false, ended = null;

  const addressOf = (text) => {
    try {
      const url = new URL(/^[a-z]+:\/\//i.test(text.trim()) ? text.trim() : `https://${text.trim()}`);
      const local = url.protocol === "http:" && url.hostname.endsWith(".localhost");
      if ((url.protocol === "https:" || local) && !url.username && url.pathname === "/" && !url.search && !url.hash) return url.origin;
    } catch { /* not an address */ }
    return "";
  };
  // What the website offers to people without a network of their own; empty for nothing.
  const offered = (name) => document.querySelector(`meta[name="pillars-${name}"]`)?.content.trim() || "";
  const shared = addressOf(offered("network"));
  const last = read(localStorage, "pillars-network") || "";
  let typed = shared && last === shared ? "" : last, own = !shared || !!typed;
  const ask = async (network, path, body, bearer) => {
    const response = await fetch(`${network}/.pillars/mine/${path}`, { method: "POST", credentials: "omit", cache: "no-store",
      headers: { "Content-Type": "application/json", ...(bearer && { Authorization: `Bearer ${bearer}` }) }, body: JSON.stringify(body || {}) });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw Object.assign(new Error(result.error || response.statusText), { status: response.status });
    return result;
  };
  // What the network says about its provider is only used if it is an address to open.
  const web = (text) => { try { const url = new URL(text); return url.protocol === "https:" || (url.protocol === "http:" && url.hostname === "localhost") ? url : null; } catch { return null; } };

  // finish swaps the code that the network put behind the # for a session.
  const finish = async () => {
    const answer = new URLSearchParams(location.hash.slice(1)), started = read(sessionStorage, "pillars-attempt");
    if (location.hash) history.replaceState(null, "", location.pathname);
    // An operator can hand out this page's address with theirs filled in.
    if (answer.has("network") && !answer.has("state")) {
      typed = shared && addressOf(answer.get("network")) === shared ? "" : answer.get("network");
      own = !shared || !!typed;
    }
    // The pages of the website say which language they are in and where to return to.
    if (answer.has("lang")) Pillars.setLanguage(answer.get("lang").startsWith("zh") ? "zh" : "en");
    if (/^\/(?![/\\])/.test(answer.get("home") || "")) write(sessionStorage, "pillars-home", answer.get("home"));
    if (!answer.has("state")) return;
    write(sessionStorage, "pillars-attempt");
    // Also checks which network answers. Otherwise one that the person tried could
    // send them to another and get what that one says.
    if (!started || answer.get("state") !== started.state || addressOf(answer.get("network") || "") !== started.network || !answer.get("code")) {
      arrived = started && ["unverified", "taken"].includes(answer.get("error")) ? answer.get("error") : "failed";
      return;
    }
    try {
      const { session: secret, expiresAt } = await ask(started.network, `site?${new URLSearchParams({ site: page })}`, { code: answer.get("code"), verifier: started.verifier });
      PillarsSession.start({ network: started.network, secret, expiresAt, provider: started.provider });
    } catch { arrived = "failed"; }
  };
  const ready = finish().then(() => PillarsSession.ready);

  const signIn = async (address) => {
    const network = addressOf(address);
    if (!network) throw told("请填写网络的登录地址，例如 login.share.example.com。", "Enter the sign-in address of your network, such as login.share.example.com.");
    let about;
    try {
      const response = await fetch(`${network}/.pillars/mine/about?${new URLSearchParams({ site: page })}`, { credentials: "omit", cache: "no-store" });
      about = response.ok && await response.json();
    } catch { /* told below */ }
    if (!about?.pillars) throw told("这个地址没有应答，或者它的 Pillars 版本还不支持从网站登录。请核对地址，或请管理员升级。", "This address does not answer, or its version of Pillars does not support websites yet. Check the address, or ask the operator to update it.");
    if (!about.site) throw told(`这个网络还没有允许本网站。请管理员给中继加上 --site ${page}`, `This network does not allow this website yet. Its operator can add --site ${page} to the relay.`);
    const attempt = { network, state: random(), verifier: random(), provider: { name: web(about.provider)?.host || "", signOut: web(about.providerSignOut)?.href || "" } };
    write(sessionStorage, "pillars-attempt", attempt);
    write(localStorage, "pillars-network", network);
    const challenge = base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(attempt.verifier))));
    location.assign(`${network}/.pillars/mine/site?${new URLSearchParams({ site: page, state: attempt.state, challenge, switch: "" })}`);
  };

  Pillars.site = {
    // A website may draw here what call("live") says. It stays in place while the page around it changes.
    stage: h("section", { id: "stage", hidden: true }),
    arrived: () => arrived,
    network: () => PillarsSession.get()?.network || "",
    watch: (changed) => { let on = !!PillarsSession.get(); PillarsSession.watch((session) => { if (on !== !!session) { on = !!session; changed(session); } }); },
    home: () => read(sessionStorage, "pillars-home") || "/",
    call: async (action, body) => {
      await ready;
      if (action === "signout") { arrived = problem = ""; ended = await PillarsSession.signOut(); return ended; }
      const session = PillarsSession.get();
      if (!session) throw told("请先登录", "sign in first", 401);
      let answer;
      try { answer = await ask(session.network, action, body, session.secret); } catch (error) {
        if (error.status === 401 && PillarsSession.get()?.secret === session.secret) PillarsSession.drop();
        throw error;
      }
      // Somebody signed out, here or in another tab, while the network was answering.
      if (PillarsSession.get()?.secret !== session.secret) throw told("请先登录", "sign in first", 401);
      if (action === "state" && session.account !== answer.account) PillarsSession.update({ account: answer.account });
      return answer;
    },
    // farewell says what signing out did, and what it left alone.
    farewell: () => ended && h("div", { className: "note stack", role: "status" },
      h("p", {}, ended.told ? t("已退出，所有标签页里的会话都已结束。", "Signed out. The session has ended in every tab.") :
        t("这个浏览器已经退出，但网络没有应答。那边的会话最迟在 12 小时内自动失效。", "This browser is signed out, but the network did not answer. The session there ends by itself within 12 hours.")),
      ended.provider?.name && h("p", { className: "small" }, t(`你在 ${ended.provider.name} 的登录没有变。`, `You may still be signed in at ${ended.provider.name}. `),
        ended.provider.signOut ? h("a", { href: ended.provider.signOut, rel: "noreferrer" }, t("也从那里退出", "Sign out there too")) :
          t("它没有提供退出地址，如需退出请到它的网站操作。", "It names no sign-out page, so sign out on its own website if you want to."))),
    // download is where this website keeps the programs for computers.
    download: () => offered("download"),
    chooser: (redraw) => {
      const start = (from) => async (event) => {
        event.preventDefault();
        if (busy) return;
        busy = from;
        problem = "";
        ended = null;
        redraw();
        try { await signIn(from === "shared" ? shared : typed); } catch (error) { problem = error.message; }
        busy = false;
        redraw();
      };
      const told = problem && h("p", { className: "note warn", role: "alert" }, problem);
      const form = h("form", { className: "stack", onsubmit: start("own") },
        h("p", { className: "small" }, t("适合自己或公司架设了 Pillars 网络的人。地址由架设网络的人提供，登录时用的也是那个网络自己的账户。", "For people whose company, or who themselves, run a Pillars network. Whoever runs it gives you the address, and you sign in with the account you have there."),
          " ", h("a", { href: "https://github.com/pillars-infra/among-clusters/blob/main/docs/edge-node.md", rel: "noreferrer" }, t("怎么架设一个", "How to run one"))),
        h("label", {}, t("你的网络的登录地址", "Sign-in address of your network"),
          h("input", { type: "text", name: "network", "data-key": "network", value: typed, required: true, inputMode: "url", autocomplete: "url", autocapitalize: "none", spellcheck: false, placeholder: "login.share.example.com", oninput: (event) => { typed = event.target.value; } })),
        h("button", { type: "submit", className: shared ? "" : "main", disabled: !!busy }, busy === "own" ? t("正在连接…", "Connecting…") : t("用这个网络的账户登录", "Sign in with this network")));
      const promise = h("p", { className: "quiet small" }, t("这个网站只是静态文件，不保存你的账户、密码或数据。", "This website is only files and keeps none of your account, password or data."));
      if (!shared) return h("div", { className: "stack" }, told, form, promise);
      const more = h("details", { open: own, ontoggle: (event) => { own = event.target.open; } }, h("summary", { "data-key": "own" }, t("使用我自己的网络", "Use my own network")), form);
      return h("div", { className: "stack" }, told,
        h("button", { type: "button", className: "main", "data-key": "shared", disabled: !!busy, onclick: start("shared") }, busy === "shared" ? t("正在连接…", "Connecting…") : t("登录公共网络", "Sign in to the public network")),
        h("p", { className: "small" }, t(`不需要自己架设任何东西。公共网络（${new URL(shared).host}）由本网站提供，登录后只能看到你自己的电脑。`, `Nothing to set up. This website offers the public network (${new URL(shared).host}), and you see only your own computers there.`)),
        more, promise);
    },
  };
}
