package com.xlt;

import android.app.KeyguardManager;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.graphics.Point;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.Looper;
import android.os.SystemClock;
import android.view.KeyEvent;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedOutputStream;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.EOFException;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Phone-side helper of 小灵通, started by adb with app_process.
 *
 * Wire format, big endian:
 *   request:  u32 length, JSON {"op": ..., ...}
 *   response: u32 length, JSON {"ok": ..., ...}, u32 length, binary payload
 *
 * The process exits (restoring the screen) once every client has been gone for a few seconds.
 */
public final class Main {
    private static final int EXIT_AFTER_MS = 5000;
    private static final AtomicInteger clients = new AtomicInteger();
    private static volatile long lastClient = SystemClock.uptimeMillis();

    private static String name;

    /** Name of this helper's socket. */
    static String name() {
        return name;
    }

    static void log(String s) {
        System.out.println("[xlt] " + s);
    }

    public static void main(String[] args) throws Exception {
        Looper.prepareMainLooper();
        if (args[0].equals("--guard")) {
            Screen.guard();
        }
        name = args[0];
        Sys.init();
        LocalServerSocket server = new LocalServerSocket(args[0]);
        log("ready " + args[0]);
        Runtime.getRuntime().addShutdownHook(new Thread(() -> Screen.turnOn("exit")));
        new Thread(() -> {
            while (true) {
                try {
                    LocalSocket s = server.accept();
                    clients.incrementAndGet();
                    new Thread(() -> serve(s), "client").start();
                } catch (Exception e) {
                    log("accept: " + e);
                    System.exit(1);
                }
            }
        }, "accept").start();
        new Thread(() -> {
            while (clients.get() > 0 || SystemClock.uptimeMillis() - lastClient < EXIT_AFTER_MS) {
                SystemClock.sleep(500);
            }
            Screen.turnOn("disconnected");
            Ui.release();
            System.exit(0);
        }, "idle-exit").start();
        Looper.loop();
    }

    private static void serve(LocalSocket s) {
        try {
            DataInputStream in = new DataInputStream(s.getInputStream());
            DataOutputStream out = new DataOutputStream(new BufferedOutputStream(s.getOutputStream(), 64 * 1024));
            while (true) {
                int len = in.readInt();
                if (len < 0 || len > 8 * 1024 * 1024) {
                    throw new IllegalStateException("bad request length " + len);
                }
                byte[] raw = new byte[len];
                in.readFully(raw);
                JSONObject res = new JSONObject();
                byte[] bin = null;
                long t0 = SystemClock.uptimeMillis();
                try {
                    bin = handle(new JSONObject(new String(raw, StandardCharsets.UTF_8)), res);
                    res.put("ok", true);
                } catch (OpError e) {
                    res.put("ok", false).put("code", e.code).put("error", e.getMessage());
                } catch (Throwable e) {
                    Throwable c = e;
                    while (c.getCause() != null) {
                        c = c.getCause();
                    }
                    log("op failed: " + android.util.Log.getStackTraceString(e));
                    res.put("ok", false).put("code", "helper_error").put("error", String.valueOf(c));
                }
                res.put("ms", SystemClock.uptimeMillis() - t0);
                byte[] js = res.toString().getBytes(StandardCharsets.UTF_8);
                out.writeInt(js.length);
                out.write(js);
                out.writeInt(bin == null ? 0 : bin.length);
                if (bin != null) {
                    out.write(bin);
                }
                out.flush();
            }
        } catch (EOFException e) {
            // the client left
        } catch (Exception e) {
            log("client: " + e);
        } finally {
            lastClient = SystemClock.uptimeMillis();
            clients.decrementAndGet();
            try {
                s.close();
            } catch (Exception e) {
                log("close: " + e);
            }
        }
    }

    private static byte[] handle(JSONObject a, JSONObject r) throws Exception {
        switch (a.getString("op")) {
            case "ping":
                return null;
            case "state":
                putSize(r);
                r.put("rotation", Shot.display().getRotation());
                r.put("interactive", Sys.interactive());
                KeyguardManager guard = (KeyguardManager) Sys.context().getSystemService(Context.KEYGUARD_SERVICE);
                r.put("locked", guard.isKeyguardLocked());
                r.put("has_password", guard.isKeyguardSecure());
                r.put("screen_off_mode", Screen.isOff());
                r.put("touch_locked", Screen.touchLocked());
                r.put("last_exit", Screen.lastExit());
                return null;
            case "gesture":
                Input.gesture(a.getJSONArray("pointers"));
                return null;
            case "key":
                for (int i = 0; i < a.optInt("count", 1); i++) {
                    Input.key(a.getInt("code"), a.optInt("meta", 0), a.optInt("hold", 0));
                }
                return null;
            case "text":
                r.put("via", type(a.getString("text"), a.optBoolean("replace"), a.optString("mode", "auto")));
                return null;
            case "ui":
                if (a.optInt("idle", 0) > 0) {
                    r.put("idle", Ui.waitIdle(a.getInt("idle"), a.optInt("timeout", 2000)));
                }
                r.put("tree", Ui.dump(a.optBoolean("all")));
                putSize(r);
                return null;
            case "shot":
                return Shot.take(a, r);
            case "clip_get":
                r.put("text", clip());
                return null;
            case "clip_set":
                setClip(a.getString("text"));
                return null;
            case "screen_off":
                Screen.turnOff(a.optBoolean("lock_touch", true));
                r.put("touch_locked", Screen.touchLocked());
                return null;
            case "screen_on":
                if (!Screen.turnOn("request")) {
                    throw new OpError("panel_failed", "屏幕没有恢复亮屏，请连按两次手机电源键");
                }
                return null;
            case "wake":
                Screen.wake();
                return null;
            case "keep_awake":
                Sys.keepAwake();
                return null;
            case "apps":
                r.put("apps", apps(a.optBoolean("system")));
                return null;
            default:
                throw new OpError("bad_op", "未知操作 " + a.getString("op"));
        }
    }

    private static void putSize(JSONObject r) throws Exception {
        Point p = Shot.size();
        r.put("width", p.x).put("height", p.y);
    }

    /** Setting the text directly avoids Chinese IMEs turning injected letters into pinyin candidates. */
    private static String type(String text, boolean replace, String mode) throws Exception {
        boolean auto = mode.equals("auto");
        if ((auto || mode.equals("set")) && Ui.setText(text, replace)) {
            return "set";
        }
        if (replace) {
            Input.key(KeyEvent.KEYCODE_A, KeyEvent.META_CTRL_ON | KeyEvent.META_CTRL_LEFT_ON, 0);
            Input.key(KeyEvent.KEYCODE_DEL, 0, 0);
        }
        if (auto || mode.equals("paste")) {
            String old = clip();
            setClip(text);
            SystemClock.sleep(60);
            Input.key(KeyEvent.KEYCODE_PASTE, 0, 0);
            SystemClock.sleep(250);
            setClip(old);
            return "paste";
        }
        if (mode.equals("keys") && Input.typeKeys(text)) {
            return "keys";
        }
        throw new OpError("type_failed", "没有可输入的焦点，或这些字符不支持当前输入方式");
    }

    private static ClipboardManager clipboard() {
        return (ClipboardManager) Sys.context().getSystemService(Context.CLIPBOARD_SERVICE);
    }

    private static String clip() {
        ClipData d = clipboard().getPrimaryClip();
        if (d == null || d.getItemCount() == 0 || d.getItemAt(0).getText() == null) {
            return "";
        }
        return d.getItemAt(0).getText().toString();
    }

    private static void setClip(String text) {
        clipboard().setPrimaryClip(ClipData.newPlainText("xlt", text));
    }

    private static JSONArray apps(boolean system) throws Exception {
        PackageManager pm = Sys.context().getPackageManager();
        JSONArray out = new JSONArray();
        for (PackageInfo p : pm.getInstalledPackages(0)) {
            boolean sys = (p.applicationInfo.flags & ApplicationInfo.FLAG_SYSTEM) != 0;
            boolean launchable = pm.getLaunchIntentForPackage(p.packageName) != null;
            if (sys && !system && !launchable) {
                continue;
            }
            out.put(new JSONObject()
                    .put("package", p.packageName)
                    .put("label", String.valueOf(p.applicationInfo.loadLabel(pm)))
                    .put("version", p.versionName == null ? "" : p.versionName)
                    .put("system", sys)
                    .put("launchable", launchable)
                    .put("debuggable", (p.applicationInfo.flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0));
        }
        return out;
    }
}
