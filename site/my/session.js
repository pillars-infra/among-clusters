// Who is signed in on this website. Any page of the website can load this file on
// its own to show the account and to sign out; "My Pillars" in this folder signs in.
//
// The session stays in the memory of the open tabs (sessionStorage) and is never
// written to disk. A new tab asks the others for it, so it is gone when the last one
// closes. Signing out reaches every tab: open ones at once, and ones the browser
// brings back later, such as with the back button, before they can use it again.
"use strict";
const PillarsSession = (() => {
  const key = "pillars-session", mark = "pillars-signed-out", watchers = new Set();
  const read = (store, name) => { try { return JSON.parse(window[store].getItem(name)); } catch { return null; } };
  const write = (store, name, value) => { try { if (value) window[store].setItem(name, JSON.stringify(value)); else window[store].removeItem(name); } catch { /* private window */ } };
  const valid = (session) => !!session && typeof session.network === "string" && typeof session.secret === "string" &&
    session.since > (read("localStorage", mark) || 0) && Date.parse(session.expiresAt) > Date.now();

  let session = read("sessionStorage", key), timer;
  const keep = (next) => {
    const before = JSON.stringify(session);
    session = valid(next) ? next : null;
    write("sessionStorage", key, session);
    clearTimeout(timer);
    if (session) timer = setTimeout(check, Math.min(Date.parse(session.expiresAt) - Date.now(), 2 ** 31 - 1));
    if (JSON.stringify(session) !== before) for (const tell of watchers) tell(session);
  };
  const check = () => keep(session);

  let arrived, others;
  const ready = new Promise((done) => { arrived = done; });
  try { others = new BroadcastChannel(key); } catch { /* then every tab signs in by itself */ }
  const tell = (message) => others?.postMessage(message);
  others?.addEventListener("message", ({ data }) => {
    check();
    if (data?.ask && session) tell({ session });
    // The marker is not there where the browser refuses to store it.
    if (data?.ended && session?.since <= data.ended) keep(null);
    if (valid(data?.session) && !(session?.since > data.session.since)) { keep(data.session); arrived(); }
  });
  check();
  if (session || !others) arrived();
  else { tell({ ask: true }); setTimeout(arrived, 250); }
  addEventListener("storage", check);
  addEventListener("pageshow", check);
  document.addEventListener("visibilitychange", check);

  // drop ends the session in every tab of this browser.
  const drop = () => {
    if (!session) return;
    const ended = session.since;
    write("localStorage", mark, ended);
    keep(null);
    tell({ ended });
  };
  return {
    // ready resolves once the other tabs had time to answer.
    ready,
    get: () => { check(); return session; },
    watch: (changed) => { watchers.add(changed); return () => watchers.delete(changed); },
    start: (next) => { keep({ ...next, since: Date.now() }); tell({ session }); },
    update: (more) => { check(); if (session) { keep({ ...session, ...more }); tell({ session }); } },
    drop,
    // signOut ends the session here first, then at the network. told is false if the
    // network did not answer: the session then ends there by itself at expiresAt.
    // The identity service is never signed out of; provider says where that is done.
    signOut: async () => {
      check();
      const old = session;
      if (!old) return null;
      drop();
      let told = false;
      try {
        const { status } = await fetch(`${old.network}/.pillars/mine/signout`, { method: "POST", credentials: "omit", cache: "no-store", keepalive: true, signal: AbortSignal.timeout(8000),
          headers: { "Content-Type": "application/json", Authorization: `Bearer ${old.secret}` }, body: "{}" });
        told = status === 200 || status === 401;
      } catch { /* told stays false */ }
      return { told, expiresAt: old.expiresAt, provider: old.provider };
    },
  };
})();
