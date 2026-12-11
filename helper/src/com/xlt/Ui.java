package com.xlt;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.UiAutomation;
import android.graphics.Bitmap;
import android.graphics.Rect;
import android.os.Build;
import android.os.Bundle;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.TimeoutException;

/**
 * Reads the UI tree through UiAutomation. Android allows a single UiAutomation client per device, so the
 * connection is opened on demand and dropped shortly after the last use, to leave room for other tools.
 */
final class Ui {
    private static final int RELEASE_AFTER_MS = 700;
    private static final int MAX_NODES = 1500;
    private static HandlerThread thread;
    private static UiAutomation ua;
    private static int users;
    private static long lastUse;

    interface Use<T> {
        T run(UiAutomation ua) throws Exception;
    }

    private Ui() {
    }

    static <T> T with(Use<T> use) throws Exception {
        UiAutomation u = acquire();
        try {
            return use.run(u);
        } finally {
            synchronized (Ui.class) {
                users--;
                lastUse = SystemClock.uptimeMillis();
            }
        }
    }

    private static synchronized UiAutomation acquire() throws Exception {
        if (thread == null) {
            thread = new HandlerThread("ui");
            thread.start();
            Thread t = new Thread(Ui::releaseWhenIdle, "ui-release");
            t.setDaemon(true);
            t.start();
        }
        Throwable last = null;
        for (int i = 0; i < 12 && ua == null; i++) {
            try {
                ua = connect();
            } catch (Exception e) {
                last = e;
                Ui.class.wait(250);
            }
        }
        if (ua == null) {
            throw new OpError("ui_busy", "界面读取通道正被另一个工具占用（uiautomator、Appium 等），稍后再试：" + root(last));
        }
        users++;
        return ua;
    }

    private static Throwable root(Throwable t) {
        while (t != null && t.getCause() != null) {
            t = t.getCause();
        }
        return t;
    }

    private static UiAutomation connect() throws Exception {
        Object conn = Class.forName("android.app.UiAutomationConnection").getDeclaredConstructor().newInstance();
        UiAutomation u = (UiAutomation) UiAutomation.class
                .getDeclaredConstructor(Looper.class, Class.forName("android.app.IUiAutomationConnection"))
                .newInstance(thread.getLooper(), conn);
        UiAutomation.class.getMethod("connect", int.class).invoke(u, UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        AccessibilityServiceInfo info = u.getServiceInfo();
        info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
                | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
                | AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
        u.setServiceInfo(info);
        return u;
    }

    private static void releaseWhenIdle() {
        while (true) {
            SystemClock.sleep(200);
            synchronized (Ui.class) {
                if (users == 0 && SystemClock.uptimeMillis() - lastUse > RELEASE_AFTER_MS) {
                    release();
                }
            }
        }
    }

    static synchronized void release() {
        if (ua != null) {
            try {
                UiAutomation.class.getMethod("disconnect").invoke(ua);
            } catch (ReflectiveOperationException e) {
                Main.log("disconnect: " + root(e));
            }
            ua = null;
        }
    }

    static Bitmap screenshot() throws Exception {
        return with(UiAutomation::takeScreenshot);
    }

    /** Waits until no UI event was received for quietMs. Returns false on timeout (e.g. continuous animation). */
    static boolean waitIdle(int quietMs, int timeoutMs) throws Exception {
        return with(u -> {
            try {
                u.waitForIdle(quietMs, timeoutMs);
                return true;
            } catch (TimeoutException e) {
                return false;
            }
        });
    }

    static JSONObject dump(boolean all) throws Exception {
        return with(u -> {
            JSONArray nodes = new JSONArray();
            JSONArray windows = new JSONArray();
            String pkg = "";
            for (AccessibilityWindowInfo w : windows(u)) {
                AccessibilityNodeInfo root = w.getRoot();
                if (root == null) {
                    continue;
                }
                String rootPkg = String.valueOf(root.getPackageName());
                if (w.isActive() && w.getType() == AccessibilityWindowInfo.TYPE_APPLICATION) {
                    pkg = rootPkg;
                }
                Rect b = new Rect();
                w.getBoundsInScreen(b);
                windows.put(new JSONObject()
                        .put("type", windowType(w.getType()))
                        .put("pkg", rootPkg)
                        .put("title", str(w.getTitle()))
                        .put("active", w.isActive())
                        .put("bounds", rect(b)));
                // The keys of an on-screen keyboard are noise, unless it fills the screen and shows the field itself.
                boolean keys = w.getType() == AccessibilityWindowInfo.TYPE_INPUT_METHOD && b.top > Shot.size().y / 5;
                if (all || !keys) {
                    walk(root, nodes, windows.length() - 1, 0, all, "");
                }
            }
            return new JSONObject()
                    .put("pkg", pkg)
                    .put("windows", windows)
                    .put("nodes", nodes)
                    .put("truncated", nodes.length() >= MAX_NODES);
        });
    }

    /** Right after connecting, the window list is empty or incomplete until the system pushes it. */
    private static List<AccessibilityWindowInfo> windows(UiAutomation u) {
        List<AccessibilityWindowInfo> list = u.getWindows();
        for (int i = 0; i < 40; i++) {
            for (AccessibilityWindowInfo w : list) {
                if (w.isActive() && w.getRoot() != null) {
                    return list;
                }
            }
            SystemClock.sleep(50);
            list = u.getWindows();
        }
        return list;
    }

    private static String windowType(int t) {
        switch (t) {
            case AccessibilityWindowInfo.TYPE_APPLICATION:
                return "app";
            case AccessibilityWindowInfo.TYPE_INPUT_METHOD:
                return "keyboard";
            case AccessibilityWindowInfo.TYPE_SYSTEM:
                return "system";
            default:
                return "other";
        }
    }

    private static JSONArray rect(Rect r) {
        return new JSONArray().put(r.left).put(r.top).put(r.right).put(r.bottom);
    }

    private static String str(CharSequence s) {
        return s == null ? "" : s.toString().trim();
    }

    private static boolean actionable(AccessibilityNodeInfo n) {
        return n.isClickable() || n.isLongClickable() || n.isScrollable() || n.isEditable() || n.isCheckable();
    }

    /** label is the name of the closest actionable ancestor: repeating it for its icon and caption would be noise. */
    private static void walk(AccessibilityNodeInfo n, JSONArray out, int window, int depth, boolean all, String label)
            throws JSONException {
        if (n == null || out.length() >= MAX_NODES || !n.isVisibleToUser()) {
            return;
        }
        String text = str(n.getText());
        String desc = str(n.getContentDescription());
        boolean act = actionable(n);
        boolean absorb = false;
        if (act && !n.isScrollable() && text.isEmpty() && desc.isEmpty()) {
            // A clickable row usually has no text of its own: name it after the texts it contains.
            List<String> texts = new ArrayList<>();
            if (collect(n, texts, 0) && !texts.isEmpty() && texts.size() <= 6) {
                text = String.join(" | ", texts);
                absorb = !all;
            }
        }
        boolean repeats = !label.isEmpty() && (text.isEmpty() || text.equals(label)) && (desc.isEmpty() || desc.equals(label));
        Rect b = new Rect();
        n.getBoundsInScreen(b);
        if ((all || act || (!repeats && !(text.isEmpty() && desc.isEmpty()))) && b.width() > 0 && b.height() > 0) {
            String cls = str(n.getClassName());
            String id = str(n.getViewIdResourceName());
            JSONObject o = new JSONObject();
            o.put("w", window);
            o.put("d", depth);
            o.put("cls", cls.substring(cls.lastIndexOf('.') + 1));
            putIf(o, "id", id.substring(id.indexOf('/') + 1));
            putIf(o, "text", text);
            putIf(o, "desc", desc);
            if (Build.VERSION.SDK_INT >= 26) {
                putIf(o, "hint", str(n.getHintText()));
            }
            o.put("b", rect(b));
            JSONArray f = new JSONArray();
            flag(f, n.isClickable(), "clickable");
            flag(f, n.isLongClickable(), "long-clickable");
            flag(f, n.isScrollable(), "scrollable");
            flag(f, n.isEditable(), "editable");
            flag(f, n.isCheckable(), n.isChecked() ? "checked" : "unchecked");
            flag(f, n.isSelected(), "selected");
            flag(f, n.isFocused(), "focused");
            flag(f, n.isPassword(), "password");
            flag(f, !n.isEnabled(), "disabled");
            o.put("f", f);
            out.put(o);
        }
        if (absorb) {
            return;
        }
        for (int i = 0; i < n.getChildCount(); i++) {
            walk(n.getChild(i), out, window, depth + 1, all, act ? (text.isEmpty() ? desc : text) : label);
        }
    }

    /** Gathers descendant texts; returns false if a descendant is itself actionable and must stay separate. */
    private static boolean collect(AccessibilityNodeInfo n, List<String> texts, int depth) {
        if (depth > 12) {
            return false;
        }
        for (int i = 0; i < n.getChildCount(); i++) {
            AccessibilityNodeInfo c = n.getChild(i);
            if (c == null || !c.isVisibleToUser()) {
                continue;
            }
            if (actionable(c)) {
                return false;
            }
            String t = str(c.getText());
            if (t.isEmpty()) {
                t = str(c.getContentDescription());
            }
            if (!t.isEmpty()) {
                texts.add(t);
            }
            if (!collect(c, texts, depth + 1)) {
                return false;
            }
        }
        return true;
    }

    private static void flag(JSONArray f, boolean on, String name) {
        if (on) {
            f.put(name);
        }
    }

    private static void putIf(JSONObject o, String k, String v) throws JSONException {
        if (!v.isEmpty()) {
            o.put(k, v);
        }
    }

    /** Sets text directly on the focused field. Returns false if there is none or it refuses. */
    static boolean setText(String text, boolean replace) throws Exception {
        return with(u -> {
            AccessibilityNodeInfo n = u.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
            if (n == null || !n.isEditable()) {
                return false;
            }
            String value = text;
            int caret = text.length();
            boolean hint = Build.VERSION.SDK_INT >= 26 && n.isShowingHintText();
            if (!replace && !hint && n.getText() != null && n.getText().length() > 0) {
                if (n.isPassword()) {
                    return false; // the existing content is masked, so it cannot be appended to
                }
                String old = n.getText().toString();
                int s = n.getTextSelectionStart();
                int e = n.getTextSelectionEnd();
                if (s < 0 || e < s || e > old.length()) {
                    s = old.length();
                    e = s;
                }
                value = old.substring(0, s) + text + old.substring(e);
                caret = s + text.length();
            }
            Bundle b = new Bundle();
            b.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, value);
            if (!n.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, b)) {
                return false;
            }
            if (caret < value.length()) { // setting the text moves the caret to the end
                b = new Bundle();
                b.putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, caret);
                b.putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, caret);
                n.performAction(AccessibilityNodeInfo.ACTION_SET_SELECTION, b);
            }
            return true;
        });
    }
}
