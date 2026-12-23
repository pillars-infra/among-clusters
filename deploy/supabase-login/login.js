// The page Supabase Auth sends people to when a program asks it to sign them in.
// Supabase brings no page of its own. This one signs the person in, shows which
// program is asking and passes the answer back. It keeps no session: the access
// token stays in memory and is gone when the page closes.
"use strict";
(() => {
  const { url, key, providers = {}, email = false } = window.supabaseLogin;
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

  const here = location.origin + location.pathname;
  const prepare = async (storage, authorization) => {
    const verifier = base64url(crypto.getRandomValues(new Uint8Array(48)));
    const challenge = base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier))));
    storage.setItem(kept, JSON.stringify({ verifier, authorization }));
    return { code_challenge: challenge, code_challenge_method: "s256" };
  };
  const signIn = async (provider, authorization) =>
    location.assign(`${url}/auth/v1/authorize?${new URLSearchParams({ provider, redirect_to: here, ...(await prepare(sessionStorage, authorization)) })}`);
  // The link in the message opens a new tab, which shares only localStorage with this one.
  const mail = async (address, authorization) => {
    const proof = await prepare(localStorage, authorization);
    await call(`otp?${new URLSearchParams({ redirect_to: here })}`, { body: { email: address, create_user: true, ...proof } });
    show(t("请查收邮件", "Check your email"), t(`邮件已发到 ${address}，第一次登录时标题可能是“Confirm your email address”。请在几分钟内用这个浏览器打开里面的链接。`, `A message is on its way to ${address}. The first one may be titled “Confirm your email address”. Open its link in this browser within a few minutes.`));
  };
  const mailForm = (authorization) => {
    const form = document.createElement("form"), send = document.createElement("button");
    const address = Object.assign(document.createElement("input"), { type: "email", required: true, autocomplete: "email", placeholder: t("邮箱地址", "Email address") });
    address.setAttribute("aria-label", address.placeholder);
    send.textContent = t("发送登录链接", "Email me a sign-in link");
    form.append(address, send);
    form.onsubmit = (event) => {
      event.preventDefault();
      send.disabled = true;
      mail(address.value, authorization).catch(failed);
    };
    return form;
  };
  const finish = async (code) => {
    const { verifier, authorization } = JSON.parse(sessionStorage.getItem(kept) || localStorage.getItem(kept) || "{}");
    sessionStorage.removeItem(kept);
    localStorage.removeItem(kept);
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
    if (email) root.append(mailForm(authorization));
  } else failed();
})();
