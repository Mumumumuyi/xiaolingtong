"use strict";
// The mirror window: decodes the phone's H.264 stream with WebCodecs and sends input back.

const $ = (s) => document.querySelector(s);
const params = new URLSearchParams(location.hash.slice(1));
const token = params.get("token") || "";
const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
const native = (name, ...a) => (window[name] ? window[name](...a) : undefined);
const saved = (k, d) => { try { return localStorage.getItem(k) ?? d; } catch { return d; } };
const save = (k, v) => { try { localStorage.setItem(k, v); } catch { /* private mode */ } };

const QUALITY = {
  smooth: { name: "流畅", max_size: 1280, fps: 60, bit_rate: 4e6 },
  clear: { name: "清晰", max_size: 1920, fps: 60, bit_rate: 8e6 },
  full: { name: "原画", max_size: 0, fps: 60, bit_rate: 16e6 },
};
const state = {
  id: params.get("device") || "", devices: [], problems: [], ws: null, width: 0, height: 0, audio: false,
  quality: QUALITY[saved("quality", "clear")] ? saved("quality", "clear") : "clear", panel: "", history: [], mirroring: false,
};
const current = () => state.devices.find((d) => d.id === state.id);

/* ---------- service ---------- */

async function op(name, args = {}) {
  const device = state.id && !["pair", "pair-qr", "connect", "devices", "history"].includes(name) ? { device: state.id } : {};
  const r = await fetch("/api/v1/op/" + name, {
    method: "POST", headers: { Authorization: "Bearer " + token, "X-Xlt-Client": "window" }, body: JSON.stringify({ ...device, ...args }),
  });
  const j = await r.json();
  if (!j.ok) throw Object.assign(new Error(j.error), { code: j.code });
  return j;
}

/** Runs an operation and shows its outcome. */
async function run(name, args, done) {
  try {
    const r = await op(name, args);
    if (done) toast(typeof done === "function" ? done(r) : done);
    return r;
  } catch (e) {
    toast(e.message, "bad");
  }
}

function toast(text, kind = "", link, onLink) {
  const t = document.createElement("div");
  t.className = "toast " + kind;
  t.textContent = text;
  if (link) {
    const a = document.createElement("a");
    a.textContent = link;
    a.onclick = onLink;
    t.append(a);
  }
  $("#toasts").append(t);
  while ($("#toasts").children.length > 3) $("#toasts").firstChild.remove();
  setTimeout(() => { t.classList.add("out"); setTimeout(() => t.remove(), 220); }, kind === "bad" ? 6500 : 3200);
}

const send = (m) => { if (state.ws?.readyState === 1) state.ws.send(JSON.stringify(m)); };

function connect() {
  const ws = new WebSocket(`ws://${location.host}/ws?token=${encodeURIComponent(token)}`);
  ws.binaryType = "arraybuffer";
  state.ws = ws;
  ws.onopen = () => send({ t: "window" });
  ws.onmessage = (e) => (typeof e.data === "string" ? onEvent(JSON.parse(e.data)) : onPacket(e.data));
  ws.onclose = () => {
    state.mirroring = false;
    showEmpty("正在重新连接", "小灵通后台服务已断开", true);
    setTimeout(connect, 1200);
  };
}

function onEvent(m) {
  switch (m.type) {
    case "hello":
      if (state.build && state.build !== m.build) location.reload();
      state.build = m.build;
      break;
    case "devices":
      state.devices = m.devices;
      state.problems = m.problems || [];
      choose();
      break;
    case "history": state.history = m.data || []; drawHistory(); break;
    case "action":
      if (m.data.via !== "window") {
        state.history.push(m.data);
        drawHistory();
        if (state.panel !== "activity") badge(true);
      }
      break;
    case "phone":
      state.locked = { ...state.locked, [m.device]: m.locked };
      state.asleep = { ...state.asleep, [m.device]: !m.awake };
      drawStatus();
      break;
    case "touch": if (m.device === state.id) trace(m.data); break;
    case "focus":
      native("xltFocus");
      if (m.device && m.device !== state.id) select(m.device);
      break;
    case "mirroring": state.feed = m.device; break;
    case "stream_ended": state.mirroring = false; setTimeout(() => choose(true), 400); break;
    case "mirror_error":
      state.mirroring = false;
      showEmpty("投屏没有启动", m.error, false, "重试", () => choose());
      break;
    case "clipboard":
      navigator.clipboard.writeText(m.data).then(() => toast("已复制到电脑剪贴板"), () => toast("浏览器不允许写入剪贴板", "bad"));
      break;
    case "pairing": $("#qr").hidden = true; toast(m.data.message, m.data.ok ? "" : "bad"); break;
    case "toast": toast(m.data, "bad"); break;
  }
}

/* ---------- which phone ---------- */

/** Picks a phone to show and refreshes everything that depends on the device list. */
function choose(again = false) {
  const online = state.devices.filter((d) => d.online);
  if (!current() && online.length) state.id = (online.find((d) => d.default) || online[0]).id;
  const d = current();
  native("xltTitle", d ? `小灵通 ${d.name}` : "小灵通");
  drawDevices();
  drawStatus();
  if (!d || !d.online) {
    state.mirroring = false;
    const help = state.problems.length ? state.problems.join("\n") : "用数据线连接手机并打开 USB 调试\n或者通过局域网配对";
    showEmpty(d ? "手机已断开" : "没有连接手机", help, false, "局域网连接", () => openPanel("link"));
  } else if (!state.mirroring && !document.hidden) {
    mirror(again);
  }
}

function select(id) {
  state.id = id;
  showEmpty("正在打开手机画面", "", true);
  state.mirroring = false;
  save("device", id);
  choose();
}

/** again: the stream ended, possibly because another window changed the quality, so take what is there. */
function mirror(again = false) {
  state.mirroring = true;
  state.feed = "";
  if (!state.width) showEmpty("正在打开手机画面", "", true);
  resetDecoder();
  const { name, ...q } = QUALITY[state.quality];
  send({ t: "mirror", device: state.id, audio: state.audio, any: again, ...q });
}

document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    send({ t: "stop" }); // nobody is looking: let the phone rest
    state.mirroring = false;
  } else {
    choose();
  }
});

function showEmpty(title, text, busy, action, onAction) {
  $("#screen").hidden = true;
  state.width = 0;
  const e = $("#empty");
  e.hidden = false;
  e.classList.toggle("busy", !!busy);
  $("#empty-title").textContent = title;
  $("#empty-text").textContent = text;
  const b = $("#empty-action");
  b.hidden = !action;
  b.textContent = action || "";
  b.onclick = onAction;
}

/* ---------- picture and sound ---------- */

const video = $("#video");
const pen = video.getContext("2d", { alpha: false });
let decoder = null;
let header = null;
let needKey = true;

function resetDecoder() {
  if (decoder && decoder.state !== "closed") decoder.close();
  decoder = null;
  needKey = true;
}

function newDecoder() {
  decoder = new VideoDecoder({
    output(f) {
      if (video.width !== f.displayWidth || video.height !== f.displayHeight) {
        video.width = f.displayWidth;
        video.height = f.displayHeight;
      }
      pen.drawImage(f, 0, 0);
      f.close();
      if ($("#screen").hidden) {
        $("#screen").hidden = false;
        $("#empty").hidden = true;
        layout();
        $("#keys").focus({ preventScroll: true });
      }
    },
    error(e) {
      console.error("decoder", e);
      resetDecoder();
      send({ t: "reset" });
    },
  });
}

function onPacket(buf) {
  if (state.feed !== state.id) return; // a late frame of the previous phone
  const v = new DataView(buf);
  const kind = v.getUint8(0);
  const pts = Number(v.getBigUint64(1));
  const data = new Uint8Array(buf, 9);
  if (kind === 3) {
    const w = v.getUint32(9);
    const h = v.getUint32(13);
    const turned = state.width && w > h !== state.width > state.height;
    const first = !state.width;
    Object.assign(state, { width: w, height: h });
    layout();
    if (first || turned) fit();
    return;
  }
  if (kind === 4) return onAudio(pts, data);
  if (kind === 0) {
    header = data.slice();
    resetDecoder();
    return;
  }
  if (!header) return;
  const key = kind === 1;
  if (needKey && !key) return;
  if (!decoder) {
    newDecoder();
    const sps = header.subarray(header.findIndex((b, i) => b === 1 && header[i - 1] === 0 && header[i - 2] === 0) + 1);
    const hex = (n) => n.toString(16).padStart(2, "0");
    decoder.configure({ codec: `avc1.${hex(sps[1])}${hex(sps[2])}${hex(sps[3])}`, optimizeForLatency: true });
  }
  let chunk = data;
  if (key) {
    needKey = false;
    chunk = new Uint8Array(header.length + data.length);
    chunk.set(header);
    chunk.set(data, header.length);
  }
  decoder.decode(new EncodedVideoChunk({ type: key ? "key" : "delta", timestamp: pts, data: chunk }));
}

let sound = null;
let soundAt = 0;
let soundDecoder = null;

function setAudio(on) {
  state.audio = on;
  if (on && !sound) {
    sound = new AudioContext({ sampleRate: 48000, latencyHint: "interactive" });
    soundDecoder = new AudioDecoder({
      output(a) {
        const b = sound.createBuffer(a.numberOfChannels, a.numberOfFrames, a.sampleRate);
        for (let c = 0; c < a.numberOfChannels; c++) a.copyTo(b.getChannelData(c), { planeIndex: c, format: "f32-planar" });
        a.close();
        const now = sound.currentTime;
        // Keep a small cushion; drop back to it when the network made the sound fall behind.
        if (soundAt < now || soundAt > now + 0.25) soundAt = now + 0.05;
        const s = sound.createBufferSource();
        s.buffer = b;
        s.connect(sound.destination);
        s.start(soundAt);
        soundAt += b.duration;
      },
      error(e) { console.error("audio", e); },
    });
    soundDecoder.configure({ codec: "opus", sampleRate: 48000, numberOfChannels: 2 });
  } else if (!on && sound) {
    sound.close();
    if (soundDecoder.state !== "closed") soundDecoder.close();
    sound = soundDecoder = null;
  }
  if (current()?.online) mirror();
  drawStatus();
}

function onAudio(pts, data) {
  if (soundDecoder?.state === "configured") soundDecoder.decode(new EncodedAudioChunk({ type: "key", timestamp: pts, data }));
}

/** Sizes the picture to the largest fit of the stage. */
function layout() {
  if (!state.width) return;
  const s = $("#stage");
  const k = Math.min(s.clientWidth / state.width, s.clientHeight / state.height);
  const box = $("#screen");
  box.style.width = Math.round(state.width * k) + "px";
  box.style.height = Math.round(state.height * k) + "px";
  const t = $("#trace");
  t.width = box.clientWidth * devicePixelRatio;
  t.height = box.clientHeight * devicePixelRatio;
}
addEventListener("resize", layout);

/** Asks the window to hug the picture, so there are no black borders. */
function fit() {
  if (!state.width) return;
  const tall = state.height >= state.width;
  const h = tall ? Math.min(screen.availHeight * 0.86, 940) : 0;
  const w = tall ? (h * state.width) / state.height : Math.min(screen.availWidth * 0.6, 1100);
  const side = $("#bar").offsetWidth + ($("#drawer").hidden ? 0 : 340);
  native("xltFit", Math.round(w + side), Math.round(tall ? h : (w * state.height) / state.width));
}

/* ---------- input ---------- */

const pressed = new Map(); // pointer id -> pinch or not

function point(e) {
  const r = video.getBoundingClientRect();
  const clamp = (v, max) => Math.max(0, Math.min(max - 1, Math.round(v)));
  return [clamp(((e.clientX - r.left) / r.width) * state.width, state.width), clamp(((e.clientY - r.top) / r.height) * state.height, state.height)];
}

function touch(a, id, x, y, p) {
  send({ t: "touch", a, id, x, y, w: state.width, h: state.height, p });
}

function pointer(e, a) {
  const [x, y] = point(e);
  touch(a, e.pointerId, x, y, a === 1 ? 0 : 1);
  // Ctrl + drag pinches around the centre, like scrcpy.
  if (pressed.get(e.pointerId)) touch(a, e.pointerId + 1000, state.width - x, state.height - y, a === 1 ? 0 : 1);
}

video.addEventListener("pointerdown", (e) => {
  e.preventDefault();
  $("#keys").focus({ preventScroll: true });
  if (e.button === 2) return tapKey(4);
  if (e.button === 1) return tapKey(3);
  if (e.button !== 0) return;
  video.setPointerCapture(e.pointerId);
  pressed.set(e.pointerId, e.ctrlKey);
  pointer(e, 0);
});
video.addEventListener("pointermove", (e) => { if (pressed.has(e.pointerId)) pointer(e, 2); });
for (const n of ["pointerup", "pointercancel"]) {
  video.addEventListener(n, (e) => {
    if (!pressed.has(e.pointerId)) return;
    pointer(e, 1);
    pressed.delete(e.pointerId);
  });
}
video.addEventListener("contextmenu", (e) => e.preventDefault());
video.addEventListener("wheel", (e) => {
  e.preventDefault();
  const [x, y] = point(e);
  const unit = e.deltaMode === 1 ? 3 : 100;
  send({ t: "scroll", x, y, w: state.width, h: state.height, dx: -e.deltaX / unit, dy: -e.deltaY / unit });
}, { passive: false });

function tapKey(code, meta = 0) {
  send({ t: "key", a: 0, code, meta });
  send({ t: "key", a: 1, code, meta });
}

const KEYS = {
  Enter: 66, Backspace: 67, Delete: 112, Tab: 61, Escape: 4, ArrowUp: 19, ArrowDown: 20, ArrowLeft: 21, ArrowRight: 22,
  Home: 122, End: 123, PageUp: 92, PageDown: 93,
};
const keys = $("#keys");
let typing = Promise.resolve();
let queued = "";

/** Sends typed text in order; characters typed while one request runs travel together in the next. */
function type(text) {
  queued += text;
  typing = typing.then(async () => {
    if (!queued) return;
    const t = queued;
    queued = "";
    await run("type", { text: t, quick: true });
  });
}

keys.addEventListener("keydown", (e) => {
  if (e.isComposing) return;
  const k = e.key.toLowerCase();
  if (e.ctrlKey && (k === "c" || k === "x")) {
    e.preventDefault();
    return send({ t: "copy", cut: k === "x" });
  }
  if (e.ctrlKey && k === "a") {
    e.preventDefault();
    return tapKey(29, 0x3000);
  }
  if (!e.ctrlKey && !e.altKey && KEYS[e.key]) {
    e.preventDefault();
    // Wait for text still on its way, so that Enter does not overtake it.
    typing = typing.then(() => tapKey(KEYS[e.key], e.shiftKey ? 0x41 : 0));
  }
});
keys.addEventListener("input", (e) => {
  if (e.isComposing) return;
  if (keys.value) type(keys.value);
  keys.value = "";
});
keys.addEventListener("compositionend", () => {
  if (keys.value) type(keys.value);
  keys.value = "";
});

/* ---------- agent's touches ---------- */

const marks = [];

function trace({ pointers, width, height }) {
  const now = performance.now();
  state.real = Math.max(width, height);
  for (const p of pointers) marks.push({ path: p, start: now });
  if (marks.length === pointers.length) requestAnimationFrame(drawTrace);
}

function drawTrace(now) {
  const c = $("#trace");
  const g = c.getContext("2d");
  g.clearRect(0, 0, c.width, c.height);
  // Marks use the phone's real pixels, which may be more than the video's.
  const real = state.real || Math.max(state.width, state.height);
  const k = Math.max(c.width, c.height) / real;
  const size = 22 * devicePixelRatio;
  for (let i = marks.length - 1; i >= 0; i--) {
    const { path, start } = marks[i];
    const end = path.at(-1)[0];
    const t = now - start;
    const fade = 1 - Math.max(0, t - Math.max(end, 120)) / 500;
    if (fade <= 0) {
      marks.splice(i, 1);
      continue;
    }
    const pts = path.filter((p) => p[0] <= t);
    const next = path[pts.length];
    const last = pts.at(-1) || path[0];
    let [, x, y] = last;
    if (next) {
      const f = Math.max(0, (t - last[0]) / (next[0] - last[0]));
      x += (next[1] - x) * f;
      y += (next[2] - y) * f;
    }
    g.globalAlpha = fade;
    g.strokeStyle = g.fillStyle = "#4c86f5";
    g.lineWidth = 4 * devicePixelRatio;
    g.lineCap = g.lineJoin = "round";
    g.beginPath();
    pts.forEach((p, n) => (n ? g.lineTo(p[1] * k, p[2] * k) : g.moveTo(p[1] * k, p[2] * k)));
    g.lineTo(x * k, y * k);
    g.stroke();
    g.beginPath();
    g.arc(x * k, y * k, calm ? size * 0.6 : size * (0.5 + 0.7 * (1 - fade)), 0, 7);
    g.globalAlpha = fade * 0.35;
    g.fill();
    g.globalAlpha = fade;
    g.lineWidth = 2 * devicePixelRatio;
    g.stroke();
  }
  if (marks.length) requestAnimationFrame(drawTrace);
}

/* ---------- toolbar ---------- */

const shoot = () => run("screenshot", { max: 0, format: "png" }).then((r) => {
  if (r) toast("截图已保存", "", "查看", () => native("xltReveal", r.data.path));
});

async function record() {
  const on = current()?.recording;
  const r = await run("record", { action: on ? "stop" : "start" });
  if (!r) return;
  if (on) toast("录屏已保存", "", "查看", () => native("xltReveal", r.data.path));
  else toast("开始录屏");
}

const blackout = async () => {
  const on = !current()?.blackout;
  const r = await run("blackout", { state: on ? "on" : "off" });
  if (on && r && !r.data.touch_locked) toast("这台手机不允许锁定触摸 熄屏后误碰可能仍然有效", "bad");
};
const rotate = () => run("rotate", { to: state.width > state.height ? "portrait" : "landscape" });

const BUTTONS = {
  "bar-top": [
    ["blackout", "moon", "熄屏操控 手机黑屏防误碰 电脑照常操作", "Alt+B", blackout],
    ["shot", "camera", "截图", "Alt+S", shoot],
    ["record", "video", "录屏", "Alt+R", record],
    ["rotate", "rotate-cw", "旋转屏幕", "", rotate],
    ["louder", "volume-2", "音量加", "", () => tapKey(24)],
    ["quieter", "volume-1", "音量减", "", () => tapKey(25)],
    ["audio", "headphones", "手机声音在电脑上播放", "", () => setAudio(!state.audio)],
    ["shade", "bell", "通知栏", "", () => run("panel", { which: "notifications", quick: true })],
  ],
  "bar-panels": [
    ["activity", "activity", "agent 动态", "", () => openPanel("activity")],
    ["apps", "layout-grid", "应用", "", () => openPanel("apps")],
    ["logs", "scroll-text", "日志", "", () => openPanel("logs")],
    ["link", "cable", "连接与设置", "", () => openPanel("link")],
  ],
  "bar-nav": [
    ["recents", "square", "最近任务", "", () => tapKey(187)],
    ["home", "circle", "主页", "鼠标中键", () => tapKey(3)],
    ["back", "chevron-left", "返回", "鼠标右键", () => tapKey(4)],
  ],
};
const icon = (name) => {
  const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  const u = document.createElementNS("http://www.w3.org/2000/svg", "use");
  s.setAttribute("aria-hidden", "true");
  u.setAttribute("href", "icons.svg#" + name);
  s.append(u);
  return s;
};
for (const [group, list] of Object.entries(BUTTONS)) {
  for (const [id, glyph, name, hint, act] of list) {
    const b = document.createElement("button");
    b.id = "b-" + id;
    b.setAttribute("aria-label", name);
    b.append(icon(glyph));
    b.onclick = () => {
      act();
      if (group !== "bar-panels") keys.focus({ preventScroll: true });
    };
    b.onpointerenter = () => showTip(b, name, hint);
    b.onpointerleave = b.onpointerdown = () => showTip();
    $("#" + group).append(b);
  }
}
addEventListener("keydown", (e) => {
  const f = e.altKey && { b: blackout, s: shoot, r: record }[e.key.toLowerCase()];
  if (f) {
    e.preventDefault();
    f();
  }
});

let tipTimer;
function showTip(b, text, hint) {
  clearTimeout(tipTimer);
  const t = $("#tip");
  t.hidden = true;
  if (!b) return;
  tipTimer = setTimeout(() => {
    t.textContent = text;
    if (hint) t.append(Object.assign(document.createElement("kbd"), { textContent: hint }));
    t.hidden = false;
    const r = b.getBoundingClientRect();
    t.style.left = Math.max(4, r.left - t.offsetWidth - 8) + "px";
    t.style.top = Math.max(4, Math.min(innerHeight - t.offsetHeight - 4, r.top + r.height / 2 - t.offsetHeight / 2)) + "px";
  }, 350);
}

function badge(on) {
  const b = $("#b-activity");
  b.querySelector(".dot")?.remove();
  if (on) b.append(Object.assign(document.createElement("span"), { className: "dot" }));
}

/** Reflects the state of the phone in buttons, notices and switches. */
function drawStatus() {
  const d = current() || {};
  $("#b-blackout").setAttribute("aria-pressed", !!d.blackout);
  $("#b-audio").setAttribute("aria-pressed", state.audio);
  $("#b-record").classList.toggle("recording", !!d.recording);
  $("#b-record use").setAttribute("href", "icons.svg#" + (d.recording ? "circle-stop" : "video"));
  for (const b of document.querySelectorAll("#bar-top button, #bar-nav button")) b.disabled = !d.online;
  $("#trust").checked = !!d.trusted;
  $("#trust").disabled = $("#go-wifi").disabled = $("#control").disabled = !d.online;

  const n = $("#notice");
  $("#notice use").setAttribute("href", "icons.svg#" + (d.blackout && !d.handoff && !d.paused ? "moon" : "hand"));
  if (d.online && (d.handoff || d.paused)) {
    $("#notice-text").textContent = d.handoff || "你正在操作 agent 已暂停";
    $("#notice-action").textContent = d.handoff ? "完成并交还" : "交还";
    $("#notice-action").onclick = giveBack;
    n.hidden = false;
  } else if (d.online && state.asleep?.[d.id]) {
    $("#notice-text").textContent = "手机已休眠";
    $("#notice-action").textContent = "唤醒";
    $("#notice-action").onclick = () => run("wake");
    n.hidden = false;
  } else if (d.online && state.locked?.[d.id]) {
    $("#notice-text").textContent = "手机已锁屏 锁屏画面受系统保护 请在手机上解锁";
    $("#notice-action").textContent = "";
    n.hidden = false;
  } else if (d.online && d.blackout) {
    $("#notice-text").textContent = "手机已熄屏 仍在工作 按手机电源键也能恢复";
    $("#notice-action").textContent = "恢复亮屏";
    $("#notice-action").onclick = blackout;
    n.hidden = false;
  } else {
    n.hidden = true;
  }
  $("#notice-action").hidden = !$("#notice-action").textContent;
  $("#control").textContent = d.paused ? "交还" : "接管";
  $("#control").className = d.paused ? "primary" : "";
  $("#control-title").textContent = d.paused ? "你正在操作" : "agent 可以操作";
  $("#control-text").textContent = d.paused ? "agent 已暂停 点交还后继续" : "接管后 agent 会暂停 直到你交还";
}
const giveBack = () => run("takeover", { state: "off" }, "已交还给 agent");
$("#control").onclick = () => (current()?.paused ? giveBack() : run("takeover", { state: "on" }, "已接管 agent 暂停操作"));

/* ---------- side panel ---------- */

const TITLES = { activity: "agent 动态", apps: "应用", logs: "日志", link: "连接与设置" };

function openPanel(name) {
  const was = !$("#drawer").hidden;
  if (state.panel === name) name = "";
  state.panel = name;
  $("#drawer").hidden = !name;
  for (const p of Object.keys(TITLES)) $("#b-" + p).setAttribute("aria-pressed", p === name);
  for (const s of document.querySelectorAll("#drawer section")) s.classList.toggle("on", s.dataset.panel === name);
  if (was !== !!name) fit();
  layout();
  clearTimeout(logTimer);
  if (!name) return keys.focus({ preventScroll: true });
  $("#drawer-title").textContent = TITLES[name];
  if (name === "activity") badge(false);
  if (name === "apps") loadApps();
  if (name === "logs") pollLogs();
}
$("#drawer-close").onclick = () => openPanel(state.panel);

const ACTIONS = {
  tap: "点击", "long-press": "长按", type: "输入文字", key: "按键", swipe: "滑动", "scroll-to": "滚动查找", ui: "读取界面", screenshot: "截图", wait: "等待",
  launch: "打开应用", stop: "停止应用", install: "安装应用", uninstall: "卸载应用", clear: "清除数据", open: "打开链接", shell: "执行命令", logs: "查看日志",
  crashes: "查看闪退", batch: "连续操作", blackout: "熄屏操控", record: "录屏", handoff: "请你操作", push: "传文件到手机", pull: "从手机取文件",
  rotate: "旋转屏幕", window: "打开窗口", clipboard: "剪贴板", pinch: "缩放", gesture: "手势", panel: "系统面板", wake: "唤醒", sleep: "休眠",
  permission: "应用权限", forward: "端口转发", reverse: "反向转发", apps: "查看应用", app: "应用信息", current: "查看前台应用", info: "手机信息",
  perf: "性能数据", files: "查看文件", webviews: "网页调试", devices: "查看手机", history: "操作记录", takeover: "接管", trust: "放开危险操作",
};

function drawHistory() {
  const list = state.history.filter((a) => a.via !== "window").slice(-60).reverse();
  $("#history").replaceChildren(...list.map((a) => {
    const li = document.createElement("li");
    li.className = a.ok ? "" : "bad";
    const name = document.createElement("span");
    name.textContent = ACTIONS[a.op] || a.op;
    const time = document.createElement("time");
    time.textContent = new Date(a.time).toLocaleTimeString("zh-CN", { hour12: false });
    const more = document.createElement("small");
    more.textContent = a.ok ? a.args || "" : (a.error || "").split("\n")[0];
    li.append(icon(a.ok ? "check" : "x"), name, time, more);
    return li;
  }));
}
$("#skill-cmd").onclick = (e) => navigator.clipboard.writeText(e.target.textContent).then(() => toast("已复制"));

let apps = [];
async function loadApps() {
  if (!apps.length) $("#apps").replaceChildren(...Array.from({ length: 8 }, () => Object.assign(document.createElement("li"), { className: "skeleton" })));
  const r = await run("apps");
  if (r) apps = r.data.sort((a, b) => a.system - b.system || a.label.localeCompare(b.label, "zh"));
  drawApps();
}

function drawApps() {
  const f = $("#app-find").value.trim().toLowerCase();
  $("#apps").replaceChildren(...apps.filter((a) => (a.label + a.package).toLowerCase().includes(f)).map((a) => {
    const li = document.createElement("li");
    const name = document.createElement("div");
    name.className = "name";
    name.append(Object.assign(document.createElement("strong"), { textContent: a.label }), Object.assign(document.createElement("small"), { textContent: a.version }));
    const row = document.createElement("div");
    const ops = Object.assign(document.createElement("div"), { className: "ops" });
    ops.append(row);
    const button = (text, act, danger) => {
      const b = Object.assign(document.createElement("button"), { textContent: text });
      if (danger) b.className = "danger";
      b.onclick = () => act(b);
      row.append(b);
    };
    // The second click confirms, so nothing is lost by a slip.
    const sure = (name, done, after) => (b) => {
      if (!b.dataset.sure) {
        b.dataset.sure = 1;
        const t = b.textContent;
        b.textContent = "确定" + t;
        setTimeout(() => { delete b.dataset.sure; b.textContent = t; }, 3000);
        return;
      }
      run(name, { app: a.package, confirm: true }, done).then((r) => r && after?.());
    };
    if (a.launchable) button("打开", () => run("launch", { app: a.package, quick: true }));
    button("停止", () => run("stop", { app: a.package }, "已停止"));
    button("清数据", sure("clear", "数据已清除"), true);
    if (!a.system) button("卸载", sure("uninstall", "已卸载", loadApps), true);
    li.append(name, Object.assign(document.createElement("small"), { textContent: a.package }), ops);
    return li;
  }));
}
$("#app-find").oninput = drawApps;

let logTimer;
let logPaused = false;
const logSeen = new Set();

async function pollLogs() {
  clearTimeout(logTimer);
  if (state.panel !== "logs" || !current()?.online) return;
  if (!logPaused) {
    try {
      const a = { lines: 400, level: $("#log-level").value, since: logSeen.size ? "6s" : "60s" };
      if ($("#log-app").checked) {
        const p = (await op("current")).data.package;
        if (p) a.app = p;
      }
      addLogs((await op("logs", a)).data || []);
    } catch (e) {
      addLogs([e.message]);
    }
  }
  logTimer = setTimeout(pollLogs, 1500);
}

function addLogs(lines) {
  const box = $("#log");
  const bottom = box.scrollTop + box.clientHeight > box.scrollHeight - 30;
  const f = $("#log-find").value.toLowerCase();
  for (const l of lines) {
    if (logSeen.has(l)) continue;
    logSeen.add(l);
    const m = l.match(/^\S+ (\S+)\s+\d+\s+\d+ ([VDIWEF]) (.*)$/);
    const d = document.createElement("div");
    d.className = m ? m[2] : "";
    d.textContent = m ? `${m[1].slice(0, 8)} ${m[3]}` : l;
    d.hidden = !!f && !d.textContent.toLowerCase().includes(f);
    box.append(d);
  }
  while (box.childElementCount > 1500) box.firstChild.remove();
  if (logSeen.size > 6000) [...logSeen].slice(0, 3000).forEach((l) => logSeen.delete(l));
  if (bottom) box.scrollTop = box.scrollHeight;
}
function clearLogs() {
  $("#log").replaceChildren();
}
$("#log-find").oninput = (e) => {
  const f = e.target.value.toLowerCase();
  for (const d of $("#log").children) d.hidden = !!f && !d.textContent.toLowerCase().includes(f);
};
$("#log-level").onchange = $("#log-app").onchange = () => { clearLogs(); logSeen.clear(); pollLogs(); };
$("#log-clear").onclick = clearLogs;
$("#log-pause").onclick = (e) => {
  logPaused = !logPaused;
  e.currentTarget.querySelector("use").setAttribute("href", "icons.svg#" + (logPaused ? "play" : "pause"));
  e.currentTarget.setAttribute("aria-label", logPaused ? "继续日志" : "暂停日志");
};

function drawDevices() {
  const items = state.devices.map((d) => {
    const li = document.createElement("li");
    li.className = (d.id === state.id ? "on " : "") + (d.online ? "" : "off");
    const links = [...new Set(d.links.map((l) => ({ usb: "USB", wifi: "Wi-Fi", emulator: "模拟器" })[l.split(":")[0]]))];
    const text = document.createElement("div");
    text.className = "grow";
    text.append(Object.assign(document.createElement("strong"), { textContent: d.name }),
      Object.assign(document.createElement("small"), { textContent: `Android ${d.android} ${d.online ? links.join(" 和 ") : "已断开"}` }));
    li.append(icon(links[0] === "USB" ? "usb" : links.length ? "wifi" : "smartphone"), text);
    if (d.online) li.onclick = () => d.id !== state.id && select(d.id);
    return li;
  });
  for (const p of state.problems) items.push(Object.assign(document.createElement("li"), { className: "problem", textContent: p }));
  $("#devices").replaceChildren(...items);
}

async function busy(button, work) {
  button.disabled = true;
  try { await work(); } finally { button.disabled = false; }
}
$("#go-wifi").onclick = (e) => busy(e.currentTarget, () => run("wifi", {}, (r) => r.text));
$("#go-qr").onclick = (e) => busy(e.currentTarget, async () => {
  const r = await run("pair-qr");
  if (!r) return;
  $("#qr img").src = "data:image/png;base64," + r.data.base64;
  $("#qr").hidden = false;
});
for (const name of ["pair", "connect"]) {
  $("#" + name).onsubmit = (e) => {
    e.preventDefault();
    const f = e.target;
    busy(f.querySelector("button"), () => run(name, Object.fromEntries(new FormData(f)), (r) => r.text));
  };
}
$("#trust").onchange = (e) => run("trust", { state: e.target.checked ? "on" : "off" }, (r) => r.text);
$("#top").onchange = (e) => native("xltTop", e.target.checked);
for (const [id, q] of Object.entries(QUALITY)) {
  const b = Object.assign(document.createElement("button"), { textContent: q.name });
  b.setAttribute("role", "radio");
  b.onclick = () => {
    state.quality = id;
    save("quality", id);
    drawQuality();
    if (current()?.online) mirror();
  };
  b.dataset.q = id;
  $("#quality").append(b);
}
function drawQuality() {
  for (const b of $("#quality").children) b.setAttribute("aria-checked", b.dataset.q === state.quality);
}
drawQuality();

/* ---------- files dropped on the window ---------- */

let dragDepth = 0;
addEventListener("dragenter", (e) => { e.preventDefault(); dragDepth++; $("#drop").hidden = !current()?.online; });
addEventListener("dragleave", () => { if (--dragDepth <= 0) { dragDepth = 0; $("#drop").hidden = true; } });
addEventListener("dragover", (e) => e.preventDefault());
addEventListener("drop", async (e) => {
  e.preventDefault();
  dragDepth = 0;
  $("#drop").hidden = true;
  const device = state.id; // the files belong to this phone, also when another one is selected during the upload
  if (!current()?.online) return;
  for (const f of [...e.dataTransfer.files]) {
    const apk = /\.(apk|xapk|apkm|apks)$/i.test(f.name);
    toast(`${apk ? "正在安装" : "正在发送"} ${f.name}`);
    try {
      const r = await fetch("/api/v1/upload?name=" + encodeURIComponent(f.name), { method: "POST", headers: { Authorization: "Bearer " + token }, body: f });
      const u = await r.json();
      if (!u.ok) throw new Error(u.error);
      if (apk) await run("install", { device, files: [u.path], launch: true }, `${f.name} 已安装`);
      else await run("push", { device, local: u.path }, `${f.name} 已存到手机的下载文件夹`);
    } catch (err) {
      toast(err.message, "bad");
    }
  }
});

drawStatus();
connect();
