// Lets a website show "My Pillars" for any network. The website is only files and
// learns nothing: this page talks to the network its visitor names, and that network
// signs them in with its own provider. What the page keeps stays in this browser:
// the address, and until the tab closes the session.
"use strict";
{
  const { h, t } = Pillars;
  const page = location.origin + location.pathname.replace(/index\.html$/, "");
  const read = (store, key) => { try { return JSON.parse(store.getItem(key)); } catch { return null; } };
  const write = (store, key, value) => { try { if (value) store.setItem(key, JSON.stringify(value)); else store.removeItem(key); } catch { /* private window */ } };
  const base64url = (bytes) => btoa(String.fromCharCode(...bytes)).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
  const random = () => base64url(crypto.getRandomValues(new Uint8Array(32)));
  const told = (zh, en, status) => Object.assign(new Error(t(zh, en)), { status });

  let session = read(sessionStorage, "pillars-session"), arrived = "", problem = "", busy = false;
  let typed = read(localStorage, "pillars-network") || "";

  const addressOf = (text) => {
    try {
      const url = new URL(/^[a-z]+:\/\//i.test(text.trim()) ? text.trim() : `https://${text.trim()}`);
      const local = url.protocol === "http:" && url.hostname.endsWith(".localhost");
      if ((url.protocol === "https:" || local) && !url.username && url.pathname === "/" && !url.search && !url.hash) return url.origin;
    } catch { /* not an address */ }
    return "";
  };
  const ask = async (network, path, body, bearer) => {
    const response = await fetch(`${network}/.pillars/mine/${path}`, { method: "POST", credentials: "omit", cache: "no-store",
      headers: { "Content-Type": "application/json", ...(bearer && { Authorization: `Bearer ${bearer}` }) }, body: JSON.stringify(body || {}) });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw Object.assign(new Error(result.error || response.statusText), { status: response.status });
    return result;
  };
  const forget = () => { session = null; write(sessionStorage, "pillars-session"); };

  // finish swaps the code that the network put behind the # for a session.
  const finish = async () => {
    const answer = new URLSearchParams(location.hash.slice(1)), started = read(sessionStorage, "pillars-attempt");
    if (location.hash) history.replaceState(null, "", location.pathname);
    // An operator can hand out this page's address with theirs filled in.
    if (answer.has("network") && !answer.has("state")) typed = answer.get("network");
    if (!answer.has("state")) return;
    write(sessionStorage, "pillars-attempt");
    // Also checks which network answers. Otherwise one that the person tried could
    // send them to another and get what that one says.
    if (!started || answer.get("state") !== started.state || addressOf(answer.get("network") || "") !== started.network || !answer.get("code")) {
      arrived = started && ["unverified", "taken"].includes(answer.get("error")) ? answer.get("error") : "failed";
      return;
    }
    try {
      const { session: secret } = await ask(started.network, `site?${new URLSearchParams({ site: page })}`, { code: answer.get("code"), verifier: started.verifier });
      session = { network: started.network, secret };
      write(sessionStorage, "pillars-session", session);
    } catch { arrived = "failed"; }
  };
  const ready = finish();

  const signIn = async () => {
    const network = addressOf(typed);
    if (!network) throw told("请填写网络的登录地址，例如 login.share.example.com。", "Enter the sign-in address of your network, such as login.share.example.com.");
    let about;
    try {
      const response = await fetch(`${network}/.pillars/mine/about?${new URLSearchParams({ site: page })}`, { credentials: "omit", cache: "no-store" });
      about = response.ok && await response.json();
    } catch { /* told below */ }
    if (!about?.pillars) throw told("这个地址没有应答，或者它的 Pillars 版本还不支持从网站登录。请核对地址，或请管理员升级。", "This address does not answer, or its version of Pillars does not support websites yet. Check the address, or ask the operator to update it.");
    if (!about.site) throw told(`这个网络还没有允许本网站。请管理员给中继加上 --site ${page}`, `This network does not allow this website yet. Its operator can add --site ${page} to the relay.`);
    const attempt = { network, state: random(), verifier: random() };
    write(sessionStorage, "pillars-attempt", attempt);
    write(localStorage, "pillars-network", network);
    const challenge = base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(attempt.verifier))));
    location.assign(`${network}/.pillars/mine/site?${new URLSearchParams({ site: page, state: attempt.state, challenge, switch: "" })}`);
  };

  Pillars.site = {
    arrived: () => arrived,
    network: () => session?.network || "",
    call: async (action, body) => {
      await ready;
      if (!session) throw told("请先登录", "sign in first", 401);
      const { network, secret } = session;
      if (action === "signout") { arrived = problem = ""; forget(); return ask(network, action, {}, secret); }
      try { return await ask(network, action, body, secret); } catch (error) { if (error.status === 401) forget(); throw error; }
    },
    chooser: (redraw) => h("form", { className: "stack", onsubmit: async (event) => {
      event.preventDefault();
      if (busy) return;
      busy = true;
      problem = "";
      redraw();
      try { await signIn(); } catch (error) { problem = error.message; }
      busy = false;
      redraw();
    } },
      h("label", {}, t("你的网络的登录地址", "Sign-in address of your network"),
        h("input", { type: "text", name: "network", "data-key": "network", value: typed, required: true, inputMode: "url", autocomplete: "url", autocapitalize: "none", spellcheck: false, placeholder: "login.share.example.com", oninput: (event) => { typed = event.target.value; } })),
      problem && h("p", { className: "note warn", role: "alert" }, problem),
      h("button", { type: "submit", className: "main", disabled: busy }, busy ? t("正在连接…", "Connecting…") : t("用这个网络的账户登录", "Sign in with this network")),
      h("p", { className: "quiet small" }, t("用哪家身份服务由你的网络决定。这个网站只是静态文件，不保存你的账户、密码或数据。", "Your network decides which identity service you sign in with. This website is only files and keeps none of your account, password or data."))),
  };
}
