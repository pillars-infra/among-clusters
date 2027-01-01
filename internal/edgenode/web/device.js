// Where people enter the code that a computer without a screen shows them.
"use strict";
{
  const { h, t, call } = Pillars;
  const root = document.querySelector("#app");
  const systems = () => ({ mac: "Mac", windows: "Windows", linux: t("Linux 电脑", "Linux") });
  let state = root.dataset.state || "enter", code = "", system = "", busy = false;
  const draw = () => {
    const [title, text] = {
      enter: [t("接入一台电脑", "Connect a computer"), t("在那台电脑上运行 among-node login，然后在这里输入它显示的代码。", "Run among-node login on that computer, then enter the code it shows.")],
      unknown: [t("没有找到这个代码", "This code was not found"), t("请核对字母。代码 10 分钟后失效，过期了就在那台电脑上重新运行 among-node login。", "Check the letters. A code lasts 10 minutes. If it expired, run among-node login on that computer again.")],
      found: [t(`接入这台 ${systems()[system] || "电脑"}？`, `Connect this ${systems()[system] || ""} computer?`.replace("  ", " ")), t("只有你自己刚刚在那台电脑上看到这个代码，才可以继续。如果代码是别人发给你的，请关闭这个页面，否则对方的电脑会挂在你的账户下。", "Continue only if you have just seen this code on your own computer. If somebody sent it to you, close this page: their computer would be connected to your account.")],
      done: [t("登录好了", "Signed in"), t("请回到那台电脑，它会显示接入结果。在你选出服务之前，不会分享任何东西。", "Go back to that computer to see the result. Nothing is shared until you pick a service.")],
      gone: [t("代码已经失效", "The code expired"), t("请在那台电脑上重新运行 among-node login。", "Run among-node login on that computer again.")],
      unverified: [t("这个邮箱还没有验证", "This email address is not verified"), t("请先在账户里完成邮箱验证，再在那台电脑上重新运行 among-node login。", "Verify it in your account, then run among-node login on that computer again.")],
      taken: [t("这个邮箱已经属于另一个账户", "This email address belongs to another account"), t("请联系网络管理员。", "Ask the network operator.")],
      failed: [t("登录没有完成", "Sign-in did not finish"), t("请重新输入代码再试一次。", "Enter the code to try again.")],
      trouble: [t("暂时连不上", "Cannot reach the network"), t("请稍后再试。", "Try again in a moment.")],
    }[state];
    const asks = ["enter", "unknown", "failed", "trouble"].includes(state);
    const field = asks && h("input", { type: "text", name: "code", value: code, autocomplete: "off", autocapitalize: "characters", spellcheck: false, maxLength: 12, required: true, placeholder: "BCDF-GHJK", className: "device-code", "aria-label": t("代码", "Code") });
    root.replaceChildren(h("main", { className: "center" }, h("div", { className: "corner" }, Pillars.languageButton(draw)),
      h("h1", {}, title), h("p", {}, text),
      asks && h("form", { onsubmit: (event) => { event.preventDefault(); code = field.value; step("look"); } }, field, h("button", { type: "submit", className: "main", disabled: busy }, t("继续", "Continue"))),
      state === "found" && h("p", { className: "device-code" }, code.toUpperCase()),
      state === "found" && h("button", { type: "button", className: "main", disabled: busy, onclick: () => step("login") }, t("是我的电脑，去登录", "It is mine, sign in")),
      state === "found" && h("button", { type: "button", onclick: () => { state = "enter"; code = ""; draw(); } }, t("取消", "Cancel")),
      !["found", "unknown"].includes(state) && h("a", { href: "/.pillars/mine" }, t("查看我的电脑", "See my computers"))));
    if (!busy) field?.focus?.();
  };
  const step = async (action) => {
    busy = true;
    draw();
    try {
      const answer = await call(`/.pillars/device/${action}`, { code });
      if (answer.state === "go") return location.assign(answer.address);
      ({ state, system } = { system, ...answer });
    } catch { state = "trouble"; }
    busy = false;
    draw();
  };
  // A sign-in that came back leaves its address behind; reloading it would only fail.
  if (location.pathname !== "/.pillars/device") history.replaceState(null, "", "/.pillars/device");
  draw();
}
