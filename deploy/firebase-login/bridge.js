// Makes Firebase Authentication an OpenID Connect provider. Firebase signs people
// in to its own apps, but has no address where another program can send them. This
// is that address: OpenID Connect on the outside, Firebase's email link inside.
//
// One program may use it, and only with PKCE. It keeps no sign-in of its own, so
// everybody proves their address again each time.

const cookieName = "__Host-firebase-login";
const attemptSeconds = 15 * 60;
const codeSeconds = 60;
const tokenSeconds = 5 * 60;
const firebase = "https://identitytoolkit.googleapis.com";

const text = new TextEncoder();
const base64url = (bytes) => btoa(String.fromCharCode(...new Uint8Array(bytes))).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
const encode = (value) => base64url(text.encode(JSON.stringify(value)));
const decode = (value) => JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(value.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0))));
const hash = async (value) => base64url(await crypto.subtle.digest("SHA-256", text.encode(value)));
const random = () => base64url(crypto.getRandomValues(new Uint8Array(32)));
const seconds = () => Math.floor(Date.now() / 1000);
const escape = (value) => value.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

const json = (status, body, headers = {}) => Response.json(body, { status, headers: { "Cache-Control": "no-store", ...headers } });
const cookie = (value, age) => ({ "Set-Cookie": `${cookieName}=${value}; Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=${age}` });

function readCookie(request) {
  const found = (request.headers.get("Cookie") ?? "").split(/;\s*/).find((part) => part.startsWith(`${cookieName}=`));
  try {
    return found ? decode(found.slice(cookieName.length + 1)) : undefined;
  } catch {
    return undefined;
  }
}

function page(request, status, [chineseTitle, title], [chinese, english], { form = false, headers = {} } = {}) {
  const zh = isChinese(request);
  const t = (a, b) => escape(zh ? a : b);
  const input = form ? `<form method="post" action="/authorize">
<input name="email" type="email" required maxlength="254" autocomplete="email" autofocus placeholder="${t("邮箱地址", "Email address")}" aria-label="${t("邮箱地址", "Email address")}">
<button>${t("发送登录链接", "Email me a sign-in link")}</button></form>` : "";
  return new Response(`<!doctype html>
<html lang="${zh ? "zh" : "en"}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>Pillars</title>
<style>
body { font: 16px/1.6 system-ui, sans-serif; margin: 0; }
main { max-width: 26rem; margin: 18vh auto 0; padding: 0 1.5rem; overflow-wrap: anywhere; }
h1 { font-size: 1.5rem; line-height: 1.3; }
button, input { font: inherit; box-sizing: border-box; display: block; width: 100%; min-height: 2.75rem; margin: .75rem 0; border: 1px solid; border-radius: .5rem; background: Canvas; color: CanvasText; }
input { padding: 0 .75rem; }
button { cursor: pointer; background: CanvasText; color: Canvas; }
</style>
</head>
<body><main><h1>${t(chineseTitle, title)}</h1><p>${t(chinese, english)}</p>${input}</main></body>
</html>`, {
    status,
    headers: {
      // "no-referrer" would make browsers hide where the form was sent from.
      "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store", "Referrer-Policy": "same-origin", "X-Content-Type-Options": "nosniff",
      "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'", ...headers,
    },
  });
}

const isChinese = (request) => (request.headers.get("Accept-Language") ?? "").toLowerCase().startsWith("zh");
const failed = (request, headers) => page(request, 400, ["登录没有完成", "Sign-in did not finish"],
  ["请回到刚才的页面，再试一次。邮件里的链接要用发起登录的那个浏览器打开。", "Go back to the page you came from and try again. Open the link in the message in the browser that asked for it."], { headers });

// Bridge is a single object, so a code can be used only once and there is one key.
export class Bridge {
  constructor(state, env) {
    this.storage = state.storage;
    this.env = env;
  }

  async fetch(request) {
    const { pathname, searchParams } = new URL(request.url);
    switch (`${request.method} ${pathname}`) {
      case "GET /.well-known/openid-configuration": return this.discovery();
      case "GET /keys": return json(200, { keys: [(await this.signingKey()).shown] });
      case "GET /authorize": return this.ask(request, searchParams);
      case "POST /authorize": return this.mail(request);
      case "GET /finish": return this.finish(request, searchParams);
      case "POST /token": return this.token(request);
      default: return new Response("Not found\n", { status: 404 });
    }
  }

  discovery() {
    const issuer = this.env.ISSUER;
    return json(200, {
      issuer, authorization_endpoint: `${issuer}/authorize`, token_endpoint: `${issuer}/token`, jwks_uri: `${issuer}/keys`,
      response_types_supported: ["code"], grant_types_supported: ["authorization_code"], subject_types_supported: ["public"],
      id_token_signing_alg_values_supported: ["ES256"], scopes_supported: ["openid", "email"], code_challenge_methods_supported: ["S256"],
      token_endpoint_auth_methods_supported: this.env.CLIENT_SECRET ? ["client_secret_basic", "client_secret_post"] : ["none"],
      claims_supported: ["iss", "sub", "aud", "iat", "exp", "nonce", "email", "email_verified"],
    });
  }

  ask(request, query) {
    // An unknown program or address gets no answer it could use.
    if (query.get("client_id") !== this.env.CLIENT_ID || query.get("redirect_uri") !== this.env.RETURN_TO) return failed(request);
    const state = query.get("state") ?? "", nonce = query.get("nonce") ?? "", challenge = query.get("code_challenge") ?? "";
    let error;
    if (query.get("response_type") !== "code") error = "unsupported_response_type";
    else if (!(query.get("scope") ?? "").split(" ").includes("openid")) error = "invalid_scope";
    else if (query.get("code_challenge_method") !== "S256" || !/^[\w-]{43}$/.test(challenge) || state.length + nonce.length > 1024) error = "invalid_request";
    else if (query.get("prompt") === "none") error = "login_required";
    if (error) return this.goBack({ error, state });
    return page(request, 200, ["请先登录", "Sign in to continue"], ["请填写收到邀请的那个邮箱，我们会发给你一个登录链接。", "Enter the email address that was invited. You will get a sign-in link."],
      { form: true, headers: cookie(encode({ state, nonce, challenge }), attemptSeconds) });
  }

  async mail(request) {
    const attempt = readCookie(request);
    if (!attempt?.challenge || request.headers.get("Origin") !== new URL(this.env.ISSUER).origin) return failed(request);
    const email = String((await request.formData()).get("email") ?? "").trim().toLowerCase();
    if (email.length > 254 || !/^[^\s@,]+@[^\s@,]+$/.test(email)) return failed(request);
    if (this.allows(email)) {
      try {
        await this.firebase("sendOobCode", { requestType: "EMAIL_SIGNIN", email, continueUrl: `${this.env.ISSUER}/finish`, canHandleCodeInApp: true },
          { "X-Firebase-Locale": isChinese(request) ? "zh-CN" : "en" });
      } catch (error) {
        console.error("cannot send a sign-in link:", error.message);
        return page(request, 502, ["现在发不出邮件", "The message could not be sent"], ["请稍后再试，或联系邀请你的人。", "Try again later, or ask the person who invited you."]);
      }
    }
    // The same answer for everybody, so nobody can find out who may sign in.
    return page(request, 200, ["请查收邮件", "Check your email"],
      [`如果 ${email} 可以在这里登录，登录链接已经发出。请在 15 分钟内用这个浏览器打开它。`, `If ${email} may sign in here, a link is on its way. Open it in this browser within 15 minutes.`],
      { headers: cookie(encode({ ...attempt, email }), attemptSeconds) });
  }

  // finish is where the link in the message leads. Without the cookie of the
  // browser that asked, a link that somebody else requested signs nobody in, and a
  // mail scanner that opens it does not use it up.
  async finish(request, query) {
    const attempt = readCookie(request);
    if (!attempt?.email || !this.allows(attempt.email) || !query.get("oobCode")) return failed(request);
    let person;
    try {
      const answer = await this.firebase("signInWithEmailLink", { email: attempt.email, oobCode: query.get("oobCode") });
      // The token comes straight from Firebase over TLS, so its signature adds
      // nothing (OpenID Connect Core 3.1.3.7). It is absent if a second factor is due.
      person = decode(answer.idToken.split(".")[1]);
    } catch (error) {
      console.error("a sign-in failed:", error.message);
      return failed(request, cookie("", 0));
    }
    if (person.aud !== this.env.FIREBASE_PROJECT || !person.sub || person.email_verified !== true || person.email?.toLowerCase() !== attempt.email) {
      console.error("a sign-in failed: Firebase vouches for something else");
      return failed(request, cookie("", 0));
    }
    const now = seconds(), code = random();
    const old = [...await this.storage.list({ prefix: "code:" })].filter(([, kept]) => kept.expires <= now).map(([name]) => name);
    if (old.length) await this.storage.delete(old.slice(0, 128));
    await this.storage.put(`code:${await hash(code)}`, { subject: person.sub, email: attempt.email, nonce: attempt.nonce, challenge: attempt.challenge, expires: now + codeSeconds });
    return this.goBack({ code, state: attempt.state }, cookie("", 0));
  }

  async token(request) {
    let form;
    try {
      form = await request.formData();
    } catch {
      return json(400, { error: "invalid_request" });
    }
    if (!await this.knows(request, form)) return json(401, { error: "invalid_client" }, { "WWW-Authenticate": "Basic" });
    if (form.get("grant_type") !== "authorization_code") return json(400, { error: "unsupported_grant_type" });
    const name = `code:${await hash(String(form.get("code") ?? ""))}`;
    const granted = await this.storage.get(name);
    // Of two requests with one code, only one deletes it.
    if (!granted || !await this.storage.delete(name) || granted.expires <= seconds() || form.get("redirect_uri") !== this.env.RETURN_TO ||
      await hash(String(form.get("code_verifier") ?? "")) !== granted.challenge) return json(400, { error: "invalid_grant" });
    const { secret, shown } = await this.signingKey(), now = seconds();
    const body = `${encode({ alg: "ES256", typ: "JWT", kid: shown.kid })}.${encode({
      iss: this.env.ISSUER, sub: granted.subject, aud: this.env.CLIENT_ID, iat: now, exp: now + tokenSeconds,
      ...(granted.nonce && { nonce: granted.nonce }), email: granted.email, email_verified: true,
    })}`;
    const signature = base64url(await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, secret, text.encode(body)));
    // The protocol requires an access token. This one opens nothing.
    return json(200, { access_token: random(), token_type: "Bearer", expires_in: tokenSeconds, id_token: `${body}.${signature}` });
  }

  async knows(request, form) {
    let id = form.get("client_id"), secret = form.get("client_secret") ?? "";
    const [scheme, value] = (request.headers.get("Authorization") ?? "").split(" ");
    if (scheme.toLowerCase() === "basic") {
      try {
        [id, secret] = atob(value).split(":").map((part) => decodeURIComponent(part.replaceAll("+", " ")));
      } catch {
        return false;
      }
    }
    return id === this.env.CLIENT_ID && await hash(secret ?? "") === await hash(this.env.CLIENT_SECRET ?? "");
  }

  allows(email) {
    const list = (this.env.ALLOWED ?? "").toLowerCase().split(/[\s,]+/).filter(Boolean);
    return !list.length || list.includes(email) || list.includes(email.slice(email.lastIndexOf("@")));
  }

  goBack(answer, headers) {
    const target = new URL(this.env.RETURN_TO);
    for (const [name, value] of Object.entries(answer)) if (value) target.searchParams.set(name, value);
    return new Response(null, { status: 303, headers: { Location: target.href, "Cache-Control": "no-store", "Referrer-Policy": "no-referrer", ...headers } });
  }

  async firebase(method, body, headers = {}) {
    const response = await fetch(`${this.env.FIREBASE_URL || firebase}/v1/accounts:${method}?key=${encodeURIComponent(this.env.FIREBASE_KEY)}`, {
      method: "POST", headers: { "Content-Type": "application/json", ...headers }, body: JSON.stringify(body), signal: AbortSignal.timeout(10_000),
    });
    const answer = await response.json();
    if (!response.ok) throw new Error(`Firebase answered ${response.status} ${answer.error?.message ?? ""}`);
    return answer;
  }

  // signingKey makes the key when it is first needed. It never leaves this object.
  signingKey() {
    return this.key ??= this.loadKey().catch((error) => {
      this.key = undefined;
      throw error;
    });
  }

  async loadKey() {
    const algorithm = { name: "ECDSA", namedCurve: "P-256" };
    let kept = await this.storage.get("key");
    if (!kept) {
      const pair = await crypto.subtle.generateKey(algorithm, true, ["sign", "verify"]);
      const { kty, crv, x, y, d } = await crypto.subtle.exportKey("jwk", pair.privateKey);
      kept = { kid: random().slice(0, 16), kty, crv, x, y, d };
      await this.storage.put("key", kept);
    }
    const { kid, kty, crv, x, y, d } = kept;
    return { secret: await crypto.subtle.importKey("jwk", { kty, crv, x, y, d }, algorithm, false, ["sign"]), shown: { kid, kty, crv, x, y, alg: "ES256", use: "sig" } };
  }
}

export default {
  fetch: (request, env) => env.BRIDGE.get(env.BRIDGE.idFromName("bridge")).fetch(request),
};
