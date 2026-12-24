// Run with "node --test deploy/firebase-login/bridge.test.js".
import assert from "node:assert/strict";
import { createHash, createPublicKey, randomBytes, verify } from "node:crypto";
import { beforeEach, test } from "node:test";
import { Bridge } from "./bridge.js";

const issuer = "https://bridge.example", returnTo = "https://login.share.example/.pillars/callback/backup";
const settings = { ISSUER: issuer, FIREBASE_PROJECT: "project", FIREBASE_KEY: "web-key", CLIENT_ID: "pillars", CLIENT_SECRET: "TOP:SECRET", RETURN_TO: returnTo };
const part = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");

let kept, sent, claims, broken;

class Storage {
  async get(name) { return structuredClone(kept.get(name)); }
  async put(name, value) { kept.set(name, structuredClone(value)); }
  async delete(names) { return Array.isArray(names) ? names.filter((name) => kept.delete(name)).length : kept.delete(names); }
  async list({ prefix }) { return new Map([...kept].filter(([name]) => name.startsWith(prefix))); }
}

// Firebase: links are "sent" to a list, and each one works once, for its address.
beforeEach(() => {
  [kept, sent, claims, broken] = [new Map(), [], {}, false];
  globalThis.fetch = async (address, { body }) => {
    const { pathname, searchParams } = new URL(address), asked = JSON.parse(body);
    assert.equal(searchParams.get("key"), "web-key");
    if (broken) return Response.json({ error: { message: "QUOTA_EXCEEDED" } }, { status: 400 });
    if (pathname === "/v1/accounts:sendOobCode") {
      assert.deepEqual([asked.requestType, asked.continueUrl, asked.canHandleCodeInApp], ["EMAIL_SIGNIN", `${issuer}/finish`, true]);
      sent.push({ email: asked.email, code: `oob-${sent.length}` });
      return Response.json({ email: asked.email });
    }
    assert.equal(pathname, "/v1/accounts:signInWithEmailLink");
    const link = sent.find(({ email, code, used }) => email === asked.email && code === asked.oobCode && !used);
    if (!link) return Response.json({ error: { message: "INVALID_OOB_CODE" } }, { status: 400 });
    link.used = true;
    return Response.json({ idToken: `${part({ alg: "RS256" })}.${part({ aud: "project", sub: "u1", email: asked.email, email_verified: true, ...claims })}.x` });
  };
  console.error = () => {};
});

const start = (changes) => new Bridge({ storage: new Storage() }, { ...settings, ...changes });

// person is a browser and the program that sent it here.
function person(bridge) {
  const verifier = randomBytes(32).toString("base64url");
  const query = { client_id: "pillars", redirect_uri: returnTo, response_type: "code", scope: "openid email", state: "S.1", nonce: "N", code_challenge_method: "S256",
    code_challenge: createHash("sha256").update(verifier).digest("base64url") };
  let cookie = "";
  const go = async (path, options = {}) => {
    const response = await bridge.fetch(new Request(issuer + path, { ...options, headers: { Cookie: cookie, ...options.headers } }));
    const set = response.headers.get("Set-Cookie");
    if (set) cookie = set.split(";")[0];
    return response;
  };
  return {
    go, query,
    ask: (changes) => go(`/authorize?${new URLSearchParams({ ...query, ...changes })}`),
    mail: (email, origin = issuer) => go("/authorize", { method: "POST", headers: { Origin: origin }, body: new URLSearchParams({ email }) }),
    open: (code) => go(`/finish?mode=signIn&oobCode=${code}`),
    swap: (code, changes, secret = "TOP:SECRET") => go("/token", { method: "POST", body: new URLSearchParams({ grant_type: "authorization_code", code, redirect_uri: returnTo, code_verifier: verifier, ...changes }),
      headers: { Authorization: `Basic ${btoa(`pillars:${encodeURIComponent(secret)}`)}` } }),
    async signIn(email) {
      await this.ask();
      await this.mail(email);
      return this.answer(await this.open(sent.at(-1)?.code));
    },
    answer: (response) => (response.status === 303 ? Object.fromEntries(new URL(response.headers.get("Location")).searchParams) : response.status),
  };
}

test("signs a person in once with a token that checks out", async () => {
  const bridge = start(), someone = person(bridge);
  const { code, state } = await someone.signIn(" A@Example.com ");
  assert.equal(state, "S.1");
  assert.ok(![...kept.keys()].some((name) => name.includes(code)), "the code is stored as it is");
  const answers = await Promise.all([someone.swap(code), someone.swap(code)]);
  assert.deepEqual(answers.map(({ status }) => status).sort(), [200, 400]);
  const { id_token: token } = await answers.find(({ status }) => status === 200).json();
  const [head, body, signature] = token.split(".");
  const { iss, aud, sub, nonce, email, email_verified, exp, iat } = JSON.parse(Buffer.from(body, "base64url"));
  assert.deepEqual({ iss, aud, sub, nonce, email, email_verified }, { iss: issuer, aud: "pillars", sub: "u1", nonce: "N", email: "a@example.com", email_verified: true });
  assert.equal(exp - iat, 300);

  // The same key after a restart, and never its private part.
  const { keys: [key] } = await (await start().fetch(new Request(`${issuer}/keys`))).json();
  assert.equal(key.d, undefined);
  assert.equal(key.kid, JSON.parse(Buffer.from(head, "base64url")).kid);
  assert.ok(verify("sha256", `${head}.${body}`, { key: createPublicKey({ key, format: "jwk" }), dsaEncoding: "ieee-p1363" }, Buffer.from(signature, "base64url")));
});

test("answers only the program and the address it knows", async () => {
  const someone = person(start());
  for (const changes of [{ client_id: "other" }, { redirect_uri: "https://evil.example/" }, { redirect_uri: `${returnTo}/x` }]) {
    const response = await someone.ask(changes);
    assert.deepEqual([response.status, response.headers.get("Location"), response.headers.get("Set-Cookie")], [400, null, null]);
  }
  for (const [changes, error] of [[{ code_challenge: "" }, "invalid_request"], [{ code_challenge_method: "plain" }, "invalid_request"],
    [{ response_type: "token" }, "unsupported_response_type"], [{ scope: "email" }, "invalid_scope"], [{ prompt: "none" }, "login_required"]]) {
    assert.deepEqual(someone.answer(await someone.ask(changes)), { error, state: "S.1" });
  }
});

test("a code needs the program's secret and verifier, and does not last", async (t) => {
  const bridge = start();
  for (const [changes, secret, error] of [[{}, "wrong", "invalid_client"], [{ code_verifier: "wrong" }, undefined, "invalid_grant"], [{ redirect_uri: "https://evil.example/" }, undefined, "invalid_grant"]]) {
    const someone = person(bridge);
    const { code } = await someone.signIn("a@example.com");
    assert.equal((await (await someone.swap(code, changes, secret)).json()).error, error);
  }
  const late = person(bridge);
  const { code } = await late.signIn("a@example.com");
  t.mock.timers.enable({ apis: ["Date"], now: Date.now() + 61_000 });
  assert.equal((await late.swap(code)).status, 400);
  await person(bridge).signIn("a@example.com");
  assert.equal([...kept.keys()].filter((name) => name.startsWith("code:")).length, 1, "old codes stay behind");
});

test("a link works only in the browser that asked for it", async () => {
  const bridge = start(), owner = person(bridge), other = person(bridge);
  await owner.ask();
  await owner.mail("a@example.com");
  assert.equal((await other.open("oob-0")).status, 400); // a mail scanner, or somebody tricked into opening it
  await other.ask();
  await other.mail("b@example.com");
  assert.equal((await other.open("oob-0")).status, 400);
  assert.ok(owner.answer(await owner.open("oob-0")).code);
  assert.equal((await owner.open("oob-0")).status, 400);
});

test("does not take a form from another site", async () => {
  const someone = person(start());
  await someone.ask();
  assert.equal((await someone.mail("a@example.com", "https://evil.example")).status, 400);
  assert.equal(sent.length, 0);
});

test("believes Firebase only for this project and a verified address", async () => {
  for (const wrong of [{ aud: "other" }, { email_verified: false }, { email: "b@example.com" }, { sub: "" }]) {
    claims = wrong;
    assert.equal(await person(start()).signIn("a@example.com"), 400);
  }
});

test("vouches only for listed addresses and does not tell which", async () => {
  const bridge = start({ ALLOWED: "a@example.com, @Example.org" });
  const pages = [];
  for (const email of ["a@example.com", "x@example.org", "b@example.com", "x@sub.example.org", "x@badexample.org"]) {
    const someone = person(bridge);
    await someone.ask();
    const response = await someone.mail(email);
    pages.push(`${response.status} ${(await response.text()).replaceAll(email, "")}`);
  }
  assert.deepEqual(sent.map(({ email }) => email), ["a@example.com", "x@example.org"]);
  assert.equal(new Set(pages).size, 1);
});

test("shows what people type as text, and says so when no message can be sent", async () => {
  const someone = person(start());
  await someone.ask();
  assert.ok(!(await (await someone.mail("<b>@example.com")).text()).includes("<b>"));
  broken = true;
  assert.equal((await someone.mail("a@example.com")).status, 502);
});

test("works for a program without a secret", async () => {
  const someone = person(start({ CLIENT_SECRET: undefined }));
  const { code } = await someone.signIn("a@example.com");
  const response = await someone.go("/token", { method: "POST", body: new URLSearchParams({ client_id: "other", grant_type: "authorization_code", code }) });
  assert.equal(response.status, 401);
  assert.equal((await someone.swap(code, {}, "")).status, 200);
});
