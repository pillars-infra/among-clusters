// The page Supabase Auth sends people to when a program asks it to sign them in.
// Supabase brings no page of its own. This one signs the person in, shows which
// program is asking and passes the answer back. It keeps no session: the access
// token stays in memory and is gone when the page closes.
"use strict";
(() => {
  const { url, key, providers } = window.supabaseLogin;
  const zh = navigator.language.toLowerCase().startsWith("zh");
  const t = (chinese, english) => (zh ? chinese : english);
  const root = document.querySelector("#app");
  const kept = "pillars-supabase-login";
  document.documentElement.lang = zh ? "zh" : "en";

  const show = (title, text, ...buttons) => {
    const heading = document.createElement("h1"), body = document.createElement("p");
    heading.textContent = title;
    body.textContent = text;
    root.replaceChildren(heading, body, ...buttons.map(([label, onclick, className = ""]) =>
      Object.assign(document.createElement("button"), { type: "button", textContent: label, onclick, className })));
  };
  const failed = () => show(t("登录没有完成", "Sign-in did not finish"), t("请回到刚才的页面，再试一次。", "Go back to the page you came from and try again."));
  const call = async (path, { token, body } = {}) => {
    const response = await fetch(`${url}/auth/v1/${path}`, {
      method: body ? "POST" : "GET",
      headers: { apikey: key, "Content-Type": "application/json", ...(token && { Authorization: `Bearer ${token}` }) },
      body: body && JSON.stringify(body),
    });
    if (!response.ok) throw new Error(`Supabase answered ${response.status}`);
    return response.json();
  };
  const base64url = (bytes) => btoa(String.fromCharCode(...bytes)).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");

  const signIn = async (provider, authorization) => {
    const verifier = base64url(crypto.getRandomValues(new Uint8Array(48)));
    const challenge = base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier))));
    sessionStorage.setItem(kept, JSON.stringify({ verifier, authorization }));
    location.assign(`${url}/auth/v1/authorize?${new URLSearchParams({ provider, redirect_to: location.origin + location.pathname, code_challenge: challenge, code_challenge_method: "s256" })}`);
  };
  const finish = async (code) => {
    const { verifier, authorization } = JSON.parse(sessionStorage.getItem(kept) || "{}");
    sessionStorage.removeItem(kept);
    history.replaceState(null, "", location.pathname);
    if (!verifier) return failed();
    const { access_token: token } = await call("token?grant_type=pkce", { body: { auth_code: code, code_verifier: verifier } });
    const path = `oauth/authorizations/${encodeURIComponent(authorization)}`;
    const asked = await call(path, { token });
    if (asked.redirect_url) return location.replace(asked.redirect_url); // approved before
    const answer = (action) => async () => {
      try { location.replace((await call(`${path}/consent`, { token, body: { action } })).redirect_url); } catch { failed(); }
    };
    show(t(`登录 ${asked.client.name}`, `Sign in to ${asked.client.name}`),
      t(`${asked.client.name} 会得到你的邮箱 ${asked.user.email}。`, `${asked.client.name} will receive your email address ${asked.user.email}.`),
      [t("继续", "Continue"), answer("approve"), "main"], [t("取消", "Cancel"), answer("deny")]);
  };

  const query = new URLSearchParams(location.search);
  const authorization = query.get("authorization_id");
  if (query.get("code")) finish(query.get("code")).catch(failed);
  else if (authorization) {
    show(t("请先登录", "Sign in to continue"), t("请用收到邀请的那个邮箱对应的账号。", "Use the account with the email address that was invited."),
      ...Object.entries(providers).map(([id, name]) => [t(`用 ${name} 登录`, `Continue with ${name}`), () => signIn(id, authorization).catch(failed), "main"]));
  } else failed();
})();
