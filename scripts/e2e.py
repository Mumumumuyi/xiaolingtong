"""End-to-end test on a real phone. Uses only the dedicated test app (scripts/build-testapp.sh).

Refuses to run while another app is in the foreground, because the phone may be shared.
Usage: python scripts/e2e.py [--device ID] [name filter]
"""
import json, os, re, subprocess, sys, tempfile, time, urllib.error, urllib.request

sys.stdout.reconfigure(encoding="utf-8")
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
XLT = os.path.join(ROOT, "dist", "xlt.exe")
APK = os.path.join(ROOT, "build", "testapp", "demo.apk")
PKG = "com.xlt.demo"
ARGV = sys.argv[1:]
DEVICE = ""
if ARGV[:1] == ["--device"]:
    DEVICE, ARGV = ARGV[1], ARGV[2:]
EMULATOR = DEVICE.startswith("emulator") or DEVICE.startswith("EMULATOR")
NO_DEVICE = ("devices", "history", "connect", "pair", "pair-qr", "disconnect", "use")


def cli(*a, ok=True):
    if DEVICE and a[0] not in ("api",):
        a = (a[0], "--device", DEVICE, *a[1:])
    r = subprocess.run([XLT, *a], capture_output=True, encoding="utf-8")
    if ok and r.returncode:
        raise AssertionError(r.stderr)
    return r.stdout + r.stderr


URL, TOKEN = re.findall(r"=(\S+)", cli("api"))


def http(path, body=None, token=TOKEN):
    q = urllib.request.Request(URL + path, None if body is None else json.dumps(body).encode(), {"Authorization": "Bearer " + token})
    try:
        return json.load(urllib.request.urlopen(q, timeout=180))
    except urllib.error.HTTPError as e:
        return json.load(e)


def call(name, a):
    if DEVICE and name not in NO_DEVICE:
        a = {"device": DEVICE, **a}
    return http("/api/v1/op/" + name, a)


def op(name, /, **a):
    r = call(name, a)
    if not r["ok"]:
        raise AssertionError(f"{name} {a}: [{r['code']}] {r['error']}")
    return r


def fails(code, name, /, **a):
    r = call(name, a)
    assert not r["ok"] and r["code"] == code, f"expected {code}, got {r}"
    return r


def label(target):
    return op("ui", find=target)["data"][0].get("text", "")


def hide_keyboard():
    if any(w["type"] == "keyboard" for w in op("ui")["data"]["windows"]):
        op("key", key="back")


def has(text, part):
    assert part in text, f"{part!r} not in {text!r}"


tests = []


def test(f):
    tests.append(f)
    return f


@test
def devices_are_merged():
    d = op("devices")["data"]["devices"]
    ids = [x["id"] for x in d]
    assert len(ids) == len(set(ids)) and d[0]["online"], d


@test
def install_and_launch():
    call("uninstall", {"app": PKG})  # may not be installed yet
    has(op("install", files=[APK], launch=True)["text"], "安装成功：" + PKG)
    op("wait", target="#login", timeout=10)
    assert op("current")["data"]["package"] == PKG


@test
def tap_reports_change():
    has(op("tap", target="#count")["text"], "计数 1")
    ref = op("ui", find="#count")["data"][0]["ref"]
    has(op("tap", target=ref)["text"], "计数 2")
    op("tap", target="#count", count=3)
    assert label("#count") == "计数 5", label("#count")


@test
def coordinates_and_percent():
    n = op("ui", find="#count")["data"][0]["b"]
    x, y = (n[0] + n[2]) // 2, (n[1] + n[3]) // 2
    op("tap", target=f"{x},{y}")
    assert label("#count") == "计数 6", label("#count")
    s = op("ui")["data"]
    op("tap", target=f"{x * 100 / s['width']:.2f}%,{y * 100 / s['height']:.2f}%")
    assert label("#count") == "计数 7", label("#count")


@test
def type_chinese_and_password():
    op("type", text="张三 Zhang😀", into="#name", replace=True)
    assert label("#name") == "张三 Zhang😀", label("#name")
    op("type", text="李四", into="#name")
    has(label("#name"), "李四")
    has(label("#name"), "张三")
    op("type", text="hunter2pw", into="#pwd", replace=True)
    r = op("tap", target="登录")
    has(r["text"], "密码 9 位")
    log = op("history", count=10)["text"]
    assert "hunter2pw" not in log and "（9 个字）" in log, log


@test
def type_paste_mode_restores_clipboard():
    op("clipboard", text="原来的内容")
    op("type", text="粘贴进来的", into="#name", replace=True, mode="paste")
    assert label("#name") == "粘贴进来的", label("#name")
    assert op("clipboard")["data"] == "原来的内容"


@test
def type_keys_mode():
    op("type", text="abc123", into="#name", replace=True, mode="keys")
    has(label("#name").lower().replace(" ", "").replace("'", ""), "123")


@test
def checkbox():
    op("tap", target="同意协议")
    assert "checked" in op("ui", find="同意协议")["data"][0]["f"]


@test
def gestures():
    hide_keyboard()
    for d, want in (("left", "左滑"), ("right", "右滑"), ("up", "上滑"), ("down", "下滑")):
        op("swipe", **{"from": d, "in": "#pad", "duration": 120})
        has(label("#status"), want)
    op("tap", target="#pad", count=2)
    has(label("#status"), "双击了")
    op("long-press", target="#count")
    has(label("#status"), "长按了")
    op("pinch", direction="out", at="#pad")
    has(label("#status"), "2 指手势")


@test
def scroll_to_and_back():
    op("tap", target="#name")  # the keyboard covers the list; scroll-to has to cope
    op("scroll-to", target="=条目 60")
    has(op("tap", target="=条目 60")["text"], "选了条目 60")
    op("scroll-to", target="=条目 1", direction="up")
    fails("not_found", "scroll-to", target="条目 999", max=2)


@test
def targets_fail_helpfully():
    r = fails("not_found", "tap", target="不存在的按钮", timeout=0.5)
    has(r["error"], "当前界面")
    r = fails("ambiguous", "tap", target="条目")
    has(r["error"], "--index")
    fails("stale_ref", "tap", target="e999999", timeout=0.3)
    fails("bad_args", "tap", target="5000,5000")
    fails("bad_args", "tap")
    fails("unknown_op", "tapp")


@test
def wait_works():
    fails("timeout", "wait", target="永远不出现", timeout=1)
    op("wait", target="永远不出现", gone=True, timeout=1)
    op("wait")


@test
def screenshots():
    r = op("screenshot", base64=True)["data"]
    assert max(r["width"], r["height"]) == 1024 and os.path.getsize(r["path"]) < 200_000 and r["base64"].startswith("/9j/")
    p = os.path.join(tempfile.gettempdir(), "xlt-e2e.png")
    r = op("screenshot", out=p, max=0, format="png")["data"]
    assert (r["width"], r["height"]) == (r["screen_width"], r["screen_height"])
    assert open(p, "rb").read(4) == b"\x89PNG"
    os.remove(p)
    r = op("screenshot", target="#login", max=0)["data"]
    b = op("ui", find="#login")["data"][0]["b"]
    assert (r["width"], r["height"], r["offset_x"], r["offset_y"]) == (b[2] - b[0], b[3] - b[1], b[0], b[1]), r


@test
def batch():
    r = op("batch", steps=["tap #count", {"op": "type", "args": {"text": "批量", "into": "#name", "replace": True}}, "wait 批量"])
    assert [x["ok"] for x in r["data"]] == [True] * 3
    r = fails("not_found", "batch", steps=["tap #count", "tap 没有这个 --timeout 0.3", "tap #count"])
    has(r["error"], "第 2 步")
    assert len(r["data"]) == 2


@test
def deep_link():
    op("open", url="xltdemo://order/42")
    has(label("#status"), "xltdemo://order/42")


@test
def logs_and_crash():
    op("tap", target="登录")
    has(op("logs", app=PKG, grep="XltDemo", since="30s")["text"], "login ok")
    op("tap", target="#crash", quick=True)
    time.sleep(2)
    r = op("crashes", app=PKG, count=1)["text"]
    has(r, "小灵通测试闪退")
    has(r, "MainActivity.java")
    has(op("logs", app=PKG, since="30s", level="E")["text"], "FATAL EXCEPTION")  # readable after the process died
    op("launch", app="小灵通测试", restart=True)
    op("wait", target="#login", timeout=10)


@test
def log_wait_for():
    import threading
    out = {}
    t = threading.Thread(target=lambda: out.update(op("logs", app=PKG, wait_for="login ok", timeout=15)))
    t.start()
    time.sleep(1.5)
    op("tap", target="登录", quick=True)
    t.join()
    has(out.get("text", ""), "login ok")


@test
def webview_debugging():
    r = op("webviews")["data"]
    mine = [x for x in r if PKG in x["app"]]
    assert mine and mine[0]["pages"][0]["title"] == "测试网页", r
    op("forward", action="remove", port=mine[0]["base"].rsplit(":", 1)[1])


@test
def webview_typing():
    hide_keyboard()
    n = [x for x in op("ui")["data"]["nodes"] if x["cls"] == "EditText" and x.get("id") not in ("name", "pwd")]
    assert n, "the page's input is not in the UI tree"
    op("type", text="网页中文", into=n[0]["ref"])
    op("wait", target="网页收到：网页中文", timeout=3)


@test
def files_round_trip():
    d = tempfile.mkdtemp()
    a, b = os.path.join(d, "中文 名.bin"), os.path.join(d, "back.bin")
    data = os.urandom(3_000_000)
    open(a, "wb").write(data)
    op("push", local=a, remote="/sdcard/Download/xlt-e2e/")
    has(op("files", path="/sdcard/Download/xlt-e2e")["text"], "中文 名.bin")
    op("pull", remote="/sdcard/Download/xlt-e2e/中文 名.bin", local=b)
    assert open(b, "rb").read() == data
    r = fails("pull_failed", "pull", remote="/sdcard/none", local=b)
    assert open(b, "rb").read() == data, "a failed pull damaged the existing file"
    op("shell", command="rm -r /sdcard/Download/xlt-e2e")


@test
def ports_leave_others_alone():
    before = op("reverse")["data"]
    op("reverse", action="add", port="38217", local="38218")
    assert len(op("reverse")["data"]) == len(before) + 1
    fails("port_in_use", "reverse", action="add", port="38217", local="38219")
    op("reverse", action="remove", port="38217")
    assert op("reverse")["data"] == before
    p = op("forward", action="add", port="38217")["data"]["local_port"]
    has(op("forward")["text"], p)
    op("forward", action="remove", port=p)


@test
def shell_and_guards():
    assert op("shell", command="echo 你好; exit 3")["data"] == {"stdout": "你好\n", "stderr": "", "exit_code": 3}
    fails("needs_confirm", "shell", command="reboot")
    fails("needs_confirm", "shell", command="svc power shutdown")
    fails("needs_confirm", "reboot")


@test
def app_management():
    op("permission", action="grant", app=PKG, name="CAMERA")
    has(op("app", app=PKG)["text"], "已授权：")
    assert "CAMERA" in op("app", app=PKG)["data"]["granted"]
    op("permission", action="revoke", app=PKG, name="CAMERA")
    assert any(a["package"] == PKG and a["label"] == "小灵通测试" for a in op("apps", find="小灵通")["data"])
    op("launch", app=PKG)
    assert op("perf", app=PKG)["data"]["memory_mb"] > 1
    op("stop", app=PKG)
    fails("not_running", "perf", app=PKG)
    op("clear", app=PKG)
    op("launch", app=PKG)
    op("wait", target="#login", timeout=10)


@test
def blackout():
    r = op("blackout", state="on")["data"]
    assert r == {"on": True, "touch_locked": True}
    try:
        time.sleep(1)
        has(op("shell", command="dumpsys SurfaceFlinger | grep -m1 powerMode")["text"], "Off")
        op("tap", target="#count")
        assert op("screenshot")["data"]["secure"] is False
        time.sleep(6)  # the phone must stay awake
        assert op("blackout")["data"]["on"]
    finally:
        op("blackout", state="off")
    time.sleep(0.5)
    has(op("shell", command="dumpsys SurfaceFlinger | grep -m1 powerMode")["text"], "On")


@test
def blackout_sleep_is_undone():
    if not EMULATOR:
        return print("     skipped: would lock a real phone")
    op("blackout", state="on")
    time.sleep(1)
    op("shell", command="input keyevent 26")
    time.sleep(3)
    s = op("info")["data"]["state"]
    assert s["interactive"] and not s["screen_off_mode"] and not s["touch_locked"], s
    assert not [d for d in op("devices")["data"]["devices"] if d["blackout"]]


@test
def recording():
    p = os.path.join(tempfile.gettempdir(), "xlt-e2e.mp4")
    op("record", action="start", out=p)
    fails("already_recording", "record", action="start")
    for _ in range(6):
        op("tap", target="#count")
        time.sleep(0.3)
    r = op("record", action="stop")["data"]
    probe = json.loads(subprocess.run(["ffprobe", "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,width,height,nb_read_frames:format=duration",
                                       "-of", "json", p], capture_output=True, text=True).stdout)
    s, d = probe["streams"][0], float(probe["format"]["duration"])
    assert s["codec_name"] == "h264" and int(s["nb_read_frames"]) > 5 and abs(d - r["seconds"]) < 1.5, (probe, r)
    errors = subprocess.run(["ffmpeg", "-v", "error", "-i", p, "-fps_mode", "passthrough", "-enc_time_base", "1:90000", "-f", "null", "-"], capture_output=True, text=True).stderr
    assert not errors, errors
    os.remove(p)
    fails("not_recording", "record", action="stop")


@test
def rotate():
    auto = op("shell", command="settings get system accelerometer_rotation")["text"]
    try:
        r = op("rotate", to="landscape")
        s = op("ui")["data"]
        assert s["width"] > s["height"], (r, s["width"], s["height"], s["pkg"])
        op("tap", target="#count")
        r = op("screenshot")["data"]
        assert r["width"] > r["height"]
    finally:
        op("rotate", to="portrait")
        op("shell", command="settings put system accelerometer_rotation " + auto)


@test
def panels_and_keys():
    op("panel", which="notifications")
    op("panel", which="close")
    op("key", key="home")
    assert op("current")["data"]["package"] != PKG
    op("launch", app=PKG)


@test
def cli_and_mcp():
    has(cli("ui", "#login"), "登录")
    has(cli("tap", "没有", "--timeout", "0.3", ok=False), "[not_found]")
    assert json.loads(cli("current", "--json"))["ok"]
    q = [{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18"}},
         {"jsonrpc": "2.0", "method": "notifications/initialized"},
         {"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": "phone_screenshot", "arguments": {"device": DEVICE}}},
         {"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": {"name": "phone_more", "arguments": {"op": "current", "args": {"device": DEVICE}}}}]
    r = subprocess.run([XLT, "mcp"], input="".join(json.dumps(x) + "\n" for x in q), capture_output=True, encoding="utf-8", timeout=60)
    out = {x["id"]: x["result"] for x in map(json.loads, r.stdout.splitlines())}
    assert out[2]["content"][1]["type"] == "image" and PKG in out[3]["content"][0]["text"], out.keys()


@test
def service_crash_restores_screen():
    op("blackout", state="on")
    time.sleep(1)
    subprocess.run(["taskkill", "/F", "/PID", str(http("/api/v1/ping")["pid"])], capture_output=True)
    time.sleep(8)
    has(cli("shell", "dumpsys SurfaceFlinger | grep -m1 powerMode"), "On")


def adb_serial():
    link = [d for d in http("/api/v1/op/devices", {})["data"]["devices"] if not DEVICE or DEVICE in (d["id"], d["name"])][0]["links"][0]
    return link.split(":", 1)[1]


def panel():
    r = subprocess.run(["adb", "-s", SERIAL, "shell", "dumpsys SurfaceFlinger 2>/dev/null | grep -i -m1 powerMode"], capture_output=True, text=True)
    return "On" if "On" in r.stdout else "Off"


@test
def both_processes_killed_restores_screen():
    op("blackout", state="on")
    time.sleep(1)
    assert panel() == "Off"
    subprocess.run(["taskkill", "/F", "/PID", str(http("/api/v1/ping")["pid"])], capture_output=True)
    subprocess.run(["adb", "-s", SERIAL, "shell", "pkill -9 -f 'com.xlt.Main xl[t]_'"])
    end = time.time() + 5
    while panel() == "Off":
        assert time.time() < end, "the screen stayed dark"
    cli("info")


@test
def helper_killed_keeps_blackout():
    op("blackout", state="on")
    time.sleep(1)
    subprocess.run(["adb", "-s", SERIAL, "shell", "pkill -9 -f 'com.xlt.Main xl[t]_'"])
    time.sleep(6)
    try:
        assert panel() == "Off" and op("blackout")["data"] == {"on": True, "touch_locked": True}, op("blackout")
    finally:
        op("blackout", state="off")
    assert panel() == "On"
    left = subprocess.run(["adb", "-s", SERIAL, "shell", "pgrep -fl 'Main --guar[d]'"], capture_output=True, text=True).stdout
    assert not left.strip(), left


@test
def takeover_stops_running_action():
    import threading
    op("rotate", to="portrait")
    op("scroll-to", target="=条目 1", direction="up")
    out = {}
    t = threading.Thread(target=lambda: out.update(call("scroll-to", {"target": "条目 999", "max": 30})))
    t.start()
    time.sleep(2)
    op("takeover", state="on")
    try:
        time.sleep(1)  # the list may still be settling from the last swipe
        first = op("ui")["data"]["nodes"]
        t.join(10)
        time.sleep(1)
        assert out.get("code") == "paused", out
        assert [n["b"] for n in first if n["cls"] == "TextView"][-3:] == [n["b"] for n in op("ui")["data"]["nodes"] if n["cls"] == "TextView"][-3:]
        fails("paused", "shell", command="input keyevent 4")
        fails("user_only", "takeover", state="off")
    finally:
        q = urllib.request.Request(URL + "/api/v1/op/takeover", json.dumps({"device": DEVICE, "state": "off"}).encode(),
                                   {"Authorization": "Bearer " + TOKEN, "X-Xlt-Client": "window"})
        urllib.request.urlopen(q)


@test
def forward_does_not_replace_others():
    subprocess.run(["adb", "-s", SERIAL, "forward", "tcp:38311", "tcp:1111"], check=True, capture_output=True)
    try:
        fails("port_in_use", "forward", action="add", port="2222", local="38311")
        has(op("forward")["text"], "tcp:38311 → tcp:1111")
    finally:
        subprocess.run(["adb", "-s", SERIAL, "forward", "--remove", "tcp:38311"], capture_output=True)


SERIAL = adb_serial()


def main():
    fg = op("current")["data"].get("package", "")
    if not EMULATOR and fg not in (PKG, "com.miui.home"):
        sys.exit(f"手机前台是 {fg}，可能有别人在用，测试取消")
    want = ARGV[0] if ARGV else ""
    failed = 0
    for t in tests:
        if want in t.__name__:
            a = time.time()
            try:
                if t not in (devices_are_merged, install_and_launch) and op("current")["data"].get("package") != PKG:
                    op("wake") if EMULATOR else None
                    op("launch", app=PKG)
                t()
                print(f"PASS {t.__name__} {time.time() - a:.1f}s", flush=True)
            except Exception as e:
                failed += 1
                print(f"FAIL {t.__name__}: {type(e).__name__}: {e}", flush=True)
    op("key", key="home", quick=True)
    print("failed:", failed)
    sys.exit(bool(failed))


main()
