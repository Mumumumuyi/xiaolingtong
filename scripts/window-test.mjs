// Drives the real mirror window through the DevTools protocol, with real mouse and key events.
// Usage: node scripts/window-test.mjs <device id> <folder for screenshots>
// The test app (scripts/build-testapp.sh) must be installed on the device.
import { spawn, execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const [device, out = "build/shots"] = process.argv.slice(2);
const dist = join(dirname(dirname(fileURLToPath(import.meta.url))), "dist");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
mkdirSync(out, { recursive: true });

const api = execFileSync(join(dist, "xlt.exe"), ["api"], { encoding: "utf8" });
const URL_ = api.match(/URL=(\S+)/)[1];
const TOKEN = api.match(/TOKEN=(\S+)/)[1];
async function op(name, args = {}) {
  const r = await fetch(`${URL_}/api/v1/op/${name}`, { method: "POST", headers: { Authorization: "Bearer " + TOKEN }, body: JSON.stringify({ device, ...args }) });
  return r.json();
}
const label = async (t) => (await op("ui", { find: t })).data?.[0]?.text ?? "";
const status = () => op("devices", { device: undefined }).then((r) => r.data.devices.find((d) => d.id === device));

const port = 20000 + Math.floor(Math.random() * 29000);
const child = spawn(join(dist, "小灵通.exe"), ["window", "--device", device], {
  env: { ...process.env, WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS: `--remote-debugging-port=${port}` }, stdio: "ignore",
});
let page;
for (let i = 0; i < 60 && !page; i++) {
  await sleep(250);
  page = await fetch(`http://127.0.0.1:${port}/json`).then((r) => r.json()).then((l) => l.find((p) => p.type === "page"), () => null);
}
if (!page) throw new Error("the window did not open");
const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((r) => (ws.onopen = r));
let seq = 0;
const waiting = new Map();
const problems = [];
ws.onmessage = (e) => {
  const m = JSON.parse(e.data);
  if (m.id) waiting.get(m.id)(m);
  if (m.method === "Runtime.exceptionThrown") problems.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text);
  if (m.method === "Log.entryAdded" && m.params.entry.level === "error") problems.push(m.params.entry.text + " " + (m.params.entry.url || ""));
};
const cdp = (method, params = {}) => new Promise((r) => { waiting.set(++seq, (m) => r(m.result)); ws.send(JSON.stringify({ id: seq, method, params })); });
const js = async (expression) => (await cdp("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true })).result?.value;
const shot = async (name) => writeFileSync(join(out, name + ".png"), Buffer.from((await cdp("Page.captureScreenshot", { format: "png" })).data, "base64"));
const mouse = (type, x, y, o = {}) => cdp("Input.dispatchMouseEvent", { type, x, y, button: "left", buttons: type === "mouseReleased" ? 0 : 1, clickCount: 1, ...o });
async function press(x, y, o) { await mouse("mousePressed", x, y, o); await sleep(40); await mouse("mouseReleased", x, y, o); }
const until = async (f, ms = 8000) => { for (const t = Date.now(); Date.now() - t < ms; await sleep(150)) if (await f()) return true; return false; };
const button = (id) => js(`document.getElementById("${id}").click()`);
/** Where an element of the phone's screen is in the window. */
async function at(target) {
  const b = (await op("ui", { find: target })).data[0].b;
  const size = (await op("ui")).data;
  const r = await js(`(() => { const r = document.getElementById("video").getBoundingClientRect(); return [r.left, r.top, r.width, r.height]; })()`);
  return [r[0] + ((b[0] + b[2]) / 2 / size.width) * r[2], r[1] + ((b[1] + b[3]) / 2 / size.height) * r[3]];
}

let failed = 0;
async function test(name, f) {
  try {
    const r = await f();
    if (r === false) throw new Error("condition not met");
    console.log("PASS", name);
  } catch (e) {
    failed++;
    console.log("FAIL", name, e.message);
  }
}

await cdp("Runtime.enable");
await cdp("Log.enable");
await cdp("Page.enable");
await op("launch", { app: "com.xlt.demo", restart: true });

await test("picture appears", () => until(() => js(`!document.getElementById("screen").hidden && document.getElementById("video").width > 0`)));
await test("picture is not blank", () => until(() => js(`(() => { const c = document.getElementById("video"); const d = c.getContext("2d").getImageData(0, c.height / 2, c.width, 4).data; return d.some((v, i) => i % 4 < 3 && v > 40); })()`)));
await shot("main");
await test("left click taps", async () => { await press(...(await at("#count"))); return until(async () => (await label("#count")) === "计数 1", 3000); });
await test("typing Chinese and English", async () => {
  await press(...(await at("#name")));
  await sleep(900);
  for (const c of "hello ") await cdp("Input.dispatchKeyEvent", { type: "char", text: c });
  await cdp("Input.insertText", { text: "你好" });
  return until(async () => (await label("#name")) === "hello 你好", 4000);
});
await test("backspace and cursor keys", async () => {
  const key = async (key, code) => { await cdp("Input.dispatchKeyEvent", { type: "keyDown", key, windowsVirtualKeyCode: code }); await cdp("Input.dispatchKeyEvent", { type: "keyUp", key, windowsVirtualKeyCode: code }); };
  await key("Backspace", 8);
  await key("ArrowLeft", 37);
  await sleep(300);
  await cdp("Input.insertText", { text: "X" });
  return until(async () => (await label("#name")) === "hello X你", 4000);
});
await test("right click goes back", async () => {
  await op("key", { key: "back" });
  await press(200, 300, { button: "right", buttons: 2 });
  const ok = await until(async () => (await op("current")).data.package !== "com.xlt.demo", 3000);
  await op("launch", { app: "com.xlt.demo" });
  return ok;
});
await test("drag flings", async () => {
  const [x, y] = await at("#pad");
  await mouse("mousePressed", x + 90, y);
  for (let i = 1; i <= 8; i++) { await mouse("mouseMoved", x + 90 - i * 22, y); await sleep(8); }
  await mouse("mouseReleased", x - 90, y);
  return until(async () => (await label("#status")).includes("左滑"), 3000);
});
await test("wheel scrolls", async () => {
  const [x, y] = await at("=条目 1");
  for (let i = 0; i < 4; i++) { await cdp("Input.dispatchMouseEvent", { type: "mouseWheel", x, y, deltaX: 0, deltaY: 120 }); await sleep(60); }
  return until(async () => (await op("ui", { find: "=条目 1" })).ok === false, 3000);
});
await test("agent's taps are drawn", async () => {
  const seen = js(`new Promise((r) => { const c = document.getElementById("trace"); const t = performance.now(); (function look() {
    if (c.getContext("2d").getImageData(0, 0, c.width, c.height).data.some((v) => v)) return r(true);
    performance.now() - t > 4000 ? r(false) : requestAnimationFrame(look); })(); })`);
  await op("tap", { target: "#count", quick: true });
  return seen;
});
for (const p of ["activity", "apps", "logs", "link"]) {
  await test("panel " + p, async () => {
    await button("b-" + p);
    const ok = await until(() => js(`(() => { const s = document.querySelector("#drawer section.on"); return s?.dataset.panel === "${p}" && !s.querySelector(".skeleton") && (${JSON.stringify(p)} !== "logs" || document.getElementById("log").childElementCount > 0); })()`), 12000);
    await sleep(400);
    await shot(p);
    return ok;
  });
}
await test("pairing code is shown", async () => { await button("go-qr"); const ok = await until(() => js(`!document.getElementById("qr").hidden && document.querySelector("#qr img").naturalWidth > 0`)); await js(`document.getElementById("qr").scrollIntoView()`); await shot("qr"); return ok; });
await button("drawer-close");
await test("blackout switch", async () => {
  await button("b-blackout");
  const on = await until(async () => (await status()).blackout && (await js(`document.getElementById("b-blackout").getAttribute("aria-pressed") === "true" && !document.getElementById("notice").hidden`)));
  const before = await label("#count");
  await press(...(await at("#count")));
  const works = await until(async () => (await label("#count")) !== before, 3000);
  await sleep(300);
  await shot("blackout");
  await button("notice-action");
  return on && works && (await until(async () => !(await status()).blackout));
});
await test("take over and hand back", async () => {
  const waiting = op("handoff", { reason: "请输入短信验证码", timeout: 20 });
  const shown = await until(() => js(`document.getElementById("notice-text").textContent === "请输入短信验证码" && !document.getElementById("notice").hidden`));
  await shot("handoff");
  const blocked = (await op("tap", { target: "#count" })).code === "paused" && (await op("shell", { command: "input keyevent 4" })).code === "paused";
  const looking = (await op("ui")).ok;
  await button("notice-action");
  return shown && blocked && looking && (await waiting).ok;
});
await test("screenshot and recording buttons", async () => {
  await button("b-shot");
  const ok = await until(() => js(`[...document.querySelectorAll(".toast")].some((t) => t.textContent.startsWith("截图已保存"))`));
  await button("b-record");
  const rec = await until(async () => (await status()).recording);
  await sleep(1200);
  await button("b-record");
  return ok && rec && (await until(() => js(`[...document.querySelectorAll(".toast")].some((t) => t.textContent.startsWith("录屏已保存"))`)));
});
await test("dropping a file sends it", async () => {
  await js(`(() => { const d = new DataTransfer(); d.items.add(new File(["hi"], "拖放.txt")); for (const t of ["dragenter", "dragover"]) document.getElementById("video").dispatchEvent(new DragEvent(t, { bubbles: true, dataTransfer: d })); window.dropped = d; })()`);
  await sleep(250);
  await shot("drop");
  await js(`document.getElementById("video").dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: window.dropped }))`);
  const ok = await until(async () => (await op("shell", { command: "cat /sdcard/Download/拖放.txt" })).data?.stdout === "hi");
  await op("shell", { command: "rm /sdcard/Download/拖放.txt" });
  return ok;
});
await test("sound plays", async () => {
  await button("b-audio");
  await sleep(2500);
  const ok = await js(`document.getElementById("b-audio").getAttribute("aria-pressed") === "true" && !document.getElementById("screen").hidden`);
  await button("b-audio");
  return ok;
});
await test("landscape", async () => {
  await op("rotate", { to: "landscape" });
  const ok = await until(() => js(`document.getElementById("video").width > document.getElementById("video").height`));
  await sleep(900);
  await shot("landscape");
  const fits = await js(`(() => { const b = document.getElementById("bar"); return b.scrollHeight <= b.clientHeight + 1; })()`);
  await op("rotate", { to: "portrait" });
  if (!fits) throw new Error("the toolbar is cut off");
  return ok;
});
await test("light theme", async () => { await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "light" }] }); await button("b-link"); await sleep(900); await shot("light"); return true; });
await test("no script errors", () => { if (problems.length) throw new Error(problems.join("\n")); });
await cdp("Page.close");
child.kill();
console.log("failed:", failed);
process.exit(failed ? 1 : 0);
