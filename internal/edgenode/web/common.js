// Shared by the console, the owner's panel and the visitor page. Everything that
// comes from a server is added as text, never as markup.
"use strict";
const Pillars = {};
{
  const svgTags = new Set(["svg", "path"]);
  Pillars.h = (tag, props, ...children) => {
    const node = svgTags.has(tag) ? document.createElementNS("http://www.w3.org/2000/svg", tag) : document.createElement(tag);
    for (const [name, value] of Object.entries(props || {})) {
      if (value === undefined || value === null || value === false) continue;
      if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
      else if (name in node && !svgTags.has(tag) && !["list", "form"].includes(name)) node[name] = value;
      else node.setAttribute(name, value === true ? "" : value);
    }
    node.append(...children.flat(3).filter((child) => child !== null && child !== undefined && child !== false));
    return node;
  };
  const h = Pillars.h;

  const store = { get: (key) => { try { return localStorage.getItem(key); } catch { return null; } }, set: (key, value) => { try { localStorage.setItem(key, value); } catch { /* private window */ } } };
  Pillars.language = store.get("pillars-language") || ((navigator.language || "").startsWith("zh") ? "zh" : "en");
  Pillars.setLanguage = (language) => { Pillars.language = language; store.set("pillars-language", language); document.documentElement.lang = language === "zh" ? "zh-CN" : "en"; };
  Pillars.setLanguage(Pillars.language);
  // Texts are written next to where they are used, in both languages.
  Pillars.t = (zh, en) => (Pillars.language === "zh" ? zh : en);
  const t = Pillars.t;

  Pillars.languageButton = (redraw, className) => h("button", { type: "button", className: className || "plain", lang: t("en", "zh-CN"), onclick: () => { Pillars.setLanguage(t("en", "zh")); redraw(); } }, t("English", "中文"));

  // The pages poll. Demo pages replace this function.
  Pillars.call = async (path, body) => {
    const response = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body || {}) });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw Object.assign(new Error(result.error || response.statusText), { status: response.status });
    return result;
  };

  const relative = (milliseconds) => {
    const format = new Intl.RelativeTimeFormat(Pillars.language, { numeric: "auto" });
    const minutes = Math.round(milliseconds / 60000);
    if (Math.abs(minutes) < 60) return format.format(minutes, "minute");
    if (Math.abs(minutes) < 60 * 36) return format.format(Math.round(minutes / 60), "hour");
    return format.format(Math.round(minutes / 1440), "day");
  };
  Pillars.ago = (time, now) => (now - new Date(time) < 60000 ? t("刚刚", "just now") : relative(new Date(time) - now));
  Pillars.left = (time, now) => {
    const minutes = Math.max(0, Math.ceil((new Date(time) - now) / 60000));
    if (minutes < 60) return t(`还剩 ${minutes} 分钟`, `${minutes} min left`);
    if (minutes < 60 * 48) return t(`还剩 ${Math.round(minutes / 60)} 小时`, `${Math.round(minutes / 60)} h left`);
    return t(`还剩 ${Math.round(minutes / 1440)} 天`, `${Math.round(minutes / 1440)} days left`);
  };
  Pillars.clock = (time) => new Date(time).toLocaleString(Pillars.language === "zh" ? "zh-CN" : "en", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  Pillars.size = (bytes) => (bytes < 1000 ? `${bytes} B` : bytes < 1e6 ? `${(bytes / 1e3).toFixed(0)} KB` : bytes < 1e9 ? `${(bytes / 1e6).toFixed(1)} MB` : `${(bytes / 1e9).toFixed(2)} GB`);

  // state: shut (agreed), wait (this side must act) or open (not agreed)
  Pillars.latch = (state, label) => h("div", { className: `latch ${state}` },
    h("svg", { viewBox: "0 0 60 42", "aria-hidden": "true" },
      h("path", { class: "left", d: "M8 5h16a4 4 0 0 1 4 4v7h9v10h-9v7a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4V9a4 4 0 0 1 4-4Z" }),
      h("path", { class: "right", d: "M36 5h16a4 4 0 0 1 4 4v24a4 4 0 0 1-4 4H36a4 4 0 0 1-4-4v-4h8V13h-8V9a4 4 0 0 1 4-4Z" })),
    h("span", {}, label));
  Pillars.wire = (whole) => h("div", { className: whole ? "wire" : "wire cut" });

  Pillars.toast = (text) => {
    document.querySelector(".toast")?.remove();
    const note = h("div", { className: "toast", role: "status" }, text);
    (document.querySelector("dialog[open]") || document.body).append(note);
    setTimeout(() => note.remove(), 4000);
  };
  Pillars.copy = async (text, field) => {
    try { await navigator.clipboard.writeText(text); Pillars.toast(t("已复制", "Copied")); } catch { field?.select(); Pillars.toast(t("请按 Ctrl/⌘ + C 复制", "Press Ctrl/⌘ + C to copy")); }
  };

  // dialog shows a form. submit may return nodes to show as the next step.
  Pillars.dialog = ({ title, body, action, kind, submit, cancel }) => {
    const problem = h("p", { className: "note warn", role: "alert", hidden: true });
    const close = () => { box.close(); };
    const confirm = action && h("button", { className: kind || "main", type: "submit" }, action);
    const form = h("form", { method: "dialog" }, h("h2", {}, title), body, problem,
      h("div", { className: "end-row" }, h("button", { type: "button", onclick: close }, cancel || (action ? t("取消", "Cancel") : t("完成", "Done"))), confirm));
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!action) return close();
      confirm.disabled = true;
      problem.hidden = true;
      try {
        const next = await submit(new FormData(form));
        close();
        if (next) Pillars.dialog(next);
      } catch (error) { problem.textContent = Pillars.explain(error); problem.hidden = false; }
      confirm.disabled = false;
    });
    const box = h("dialog", { onclose: () => box.remove() }, form);
    document.body.append(box);
    box.showModal();
    return box;
  };
  Pillars.radios = (name, legend, options, chosen, chips) => h("fieldset", {}, h("legend", {}, legend),
    h("div", { className: chips ? "chips" : "stack" }, options.map(([value, label, hint]) => h("label", { className: chips ? "" : "choice" },
      h("input", { type: "radio", name, value, checked: String(value) === String(chosen) }), h("span", {}, label), hint && h("small", {}, hint)))));
  Pillars.durations = (chosen) => Pillars.radios("ttl", t("多久", "For how long"), [[3600, t("1 小时", "1 hour")], [86400, t("1 天", "1 day")], [604800, t("7 天", "7 days")], [2592000, t("30 天", "30 days")]], chosen, true);

  // Error messages from the programs are in English; the usual ones get a translation.
  const known = [
    [/invitation is invalid, expired/, "邀请码无效、已过期或已被使用，请向对方要一个新的。"],
    [/directly or as web traffic/, "连不上网络，直连和网页通道都试过了。请检查网络，或问问管理员接入点是否在运行。"],
    [/cannot reach the network/, "连不上网络。它需要向外的 UDP 连接，有些办公室会拦截，可以换手机热点试试。"],
    [/not an invitation code|incomplete or damaged|missing required/, "邀请码不完整，请重新复制整段。"],
    [/already connected to this network/, "这个名字已经有一台电脑在用，请换个名字或先移除它。"],
    [/is offline; approve/, "电脑不在线，等它连上后再批准。"],
    [/review it again/, "对方刚改了地址，请核对新地址后再批准。"],
    [/is already invited as/, "这个邮箱已经在名单里了。"],
    [/not an email address/, "邮箱地址不对，请检查一下。"],
    [/already has a link/, "这个人已经有链接了，请在名单里为他换新链接。"],
    [/lowercase letters/, "名称只能用小写字母、数字和连字符，最多 40 个字符。"],
    [/1-40 characters/, "姓名需要 1 到 40 个字符。"],
    [/--allow-lan/, "这个地址是局域网里的另一台设备。确认它的主人同意后，请勾选下面的选项。"],
    [/--confirm-sensitive/, "这个端口通常用来远程控制电脑。只有确实想让别人控制这台电脑时，才勾选下面的选项。"],
    [/target must|target host/, "请填端口号，例如 3000，或本机地址，例如 127.0.0.1:3000。"],
    [/not a web page/, "这不是网页服务，不能用访问链接打开。"],
    [/named visitors are off/, "这个网络还没有启用按人访问。"],
    [/is not shared, or this computer is not connected/, "这台电脑不在线，或已经停止分享这个服务。"],
    [/at most \d+ people can have a link/, "这个服务的链接已经发满。先移除不需要的人，再生成新的。"],
    [/opened this service in another way/, "管理员用别的方式开放了这个服务，不能再生成链接。"],
    [/no longer in your account/, "这台电脑或这个人已经不在你的账户里了。"],
    [/sign-in service does not answer/, "登录服务暂时没有响应，请稍后再试。"],
    [/sign in with a new link/, "登录已失效，请用新的登录链接打开。"],
    [/Failed to fetch|NetworkError|Load failed/, "暂时连不上，正在重试。"],
  ];
  Pillars.explain = (error) => (Pillars.language === "zh" && known.find(([pattern]) => pattern.test(error.message))?.[1]) || error.message;

  // signIn spends the one-time link in the address bar, then removes it.
  Pillars.signIn = async () => {
    const secret = location.hash.slice(1);
    if (!secret) return;
    history.replaceState(null, "", location.pathname);
    await Pillars.call("/api/signin", { secret }).catch(() => {});
  };
  // watch redraws only when something changed and keeps the keyboard focus.
  Pillars.watch = (root, load, draw, every) => {
    let last = "", timer, value, problem;
    const redraw = () => {
      const focus = document.activeElement?.dataset?.key;
      draw(value, problem);
      if (focus) root.querySelector(`[data-key="${CSS.escape(focus)}"]`)?.focus();
    };
    const refresh = async () => {
      clearTimeout(timer);
      problem = undefined;
      try { value = await load(); } catch (error) { problem = error; }
      const { now, ...rest } = value || {};
      // The minute is included so that "3 min left" stays right.
      const seen = JSON.stringify([rest, Math.floor(Date.now() / 60000), problem?.message]);
      if (seen !== last) { last = seen; redraw(); }
      clearTimeout(timer); // another refresh may have run meanwhile
      timer = setTimeout(refresh, document.hidden ? every * 5 : every);
    };
    document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
    refresh();
    return { refresh, redraw };
  };
}
