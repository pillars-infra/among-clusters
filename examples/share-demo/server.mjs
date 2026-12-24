// A page to try sharing with. No dependencies: node server.mjs [port] [name of this computer]
import { createServer } from "node:http";

const port = Number(process.argv[2] || 4321), computer = (process.argv[3] || "这台电脑").replace(/[<>&]/g, ""), started = Date.now();
let waves = 0;
const open = new Set();
const state = () => `data: ${JSON.stringify({ now: Date.now(), waves, people: open.size, up: Math.floor((Date.now() - started) / 1000) })}\n\n`;
const tell = () => { for (const response of open) response.write(state()); };
setInterval(tell, 1000);

const page = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark"><title>这台电脑上的网页</title>
<style>
:root{--ground:light-dark(#fff,#0c1415);--ink:light-dark(#10211f,#e9f0ee);--quiet:light-dark(#536663,#9db0ad);--line:light-dark(#d5dedc,#2a3839);--go:light-dark(#00756c,#4fc9ba);--on:light-dark(#fff,#0c1415)}
*{box-sizing:border-box}
body{margin:0;min-height:100dvh;background:var(--ground);color:var(--ink);font:17px/1.6 system-ui,-apple-system,"PingFang SC",sans-serif;display:grid;align-content:center;padding:32px 24px}
main{width:100%;max-width:560px;margin:auto}
h1{font-size:clamp(30px,8vw,44px);line-height:1.2;margin:0 0 12px;text-wrap:balance}
p{margin:0;color:var(--quiet)}
time{display:block;margin:36px 0 4px;font-size:clamp(52px,17vw,92px);line-height:1;font-weight:600;font-variant-numeric:tabular-nums;letter-spacing:-.02em}
dl{margin:32px 0;border-top:1px solid var(--line)}
dl div{display:flex;justify-content:space-between;gap:16px;padding:12px 0;border-bottom:1px solid var(--line)}
dt{color:var(--quiet)}dd{margin:0;font-variant-numeric:tabular-nums}
button{width:100%;min-height:52px;border:0;border-radius:12px;background:var(--go);color:var(--on);font:inherit;font-weight:600;cursor:pointer}
button:active{opacity:.8}button:focus-visible{outline:3px solid var(--ink);outline-offset:3px}
</style></head><body><main>
<h1><span id="hello">你好</span><br>这个网页在<br>${computer} 上运行</h1>
<p id="line" role="status">正在连接…</p>
<time id="clock">--:--:--</time><p>由 ${computer} 每秒发来，按你的时区显示</p>
<dl><div><dt>正在看的页面</dt><dd id="people">0</dd></div><div><dt>网页已运行</dt><dd id="up">0</dd></div><div><dt>收到的招呼</dt><dd id="waves">0</dd></div></dl>
<button id="wave">向 ${computer} 打个招呼</button>
</main><script>
const $=(id)=>document.getElementById(id),visitor=__VISITOR__;
if(visitor)$("hello").textContent=visitor+"，你好";
const span=(s)=>s<60?s+" 秒":s<3600?Math.floor(s/60)+" 分钟":Math.floor(s/3600)+" 小时 "+Math.floor(s%3600/60)+" 分钟";
const live=new EventSource("live");
live.onmessage=(event)=>{const s=JSON.parse(event.data);$("line").textContent="已连接，内容是实时的";$("clock").textContent=new Date(s.now).toLocaleTimeString("zh-CN",{hour12:false});$("people").textContent=s.people;$("up").textContent=span(s.up);$("waves").textContent=s.waves};
live.onerror=()=>{$("line").textContent="连接断开了，正在重试…"};
$("wave").onclick=()=>fetch("wave",{method:"POST"});
</script></body></html>`;

createServer((request, response) => {
  const path = request.url.split("?")[0];
  if (request.method === "GET" && path === "/") {
    let visitor = "";
    try { visitor = decodeURIComponent(request.headers["x-pillars-visitor"] || "").slice(0, 40); } catch { /* not a name */ }
    response.writeHead(200, { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" });
    return response.end(page.replace("__VISITOR__", () => JSON.stringify(visitor).replaceAll("<", "\\u003c")));
  }
  if (request.method === "GET" && path === "/live") {
    response.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-store" });
    open.add(response);
    response.on("close", () => { open.delete(response); });
    return tell();
  }
  if (request.method === "POST" && path === "/wave") { waves++; tell(); response.writeHead(204); return response.end(); }
  response.writeHead(404); response.end();
}).listen(port, "127.0.0.1", () => console.log(`http://127.0.0.1:${port}`));
