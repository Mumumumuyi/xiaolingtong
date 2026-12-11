package com.xlt;

import android.os.SystemClock;
import android.view.InputDevice;
import android.view.KeyCharacterMap;
import android.view.KeyEvent;
import android.view.MotionEvent;

import org.json.JSONArray;
import org.json.JSONException;

/** Synthetic touch and key input. */
final class Input {
    private static final int STEP_MS = 8;

    private Input() {
    }

    static void key(int code, int meta, int holdMs) throws Exception {
        long down = SystemClock.uptimeMillis();
        Sys.inject(keyEvent(down, down, KeyEvent.ACTION_DOWN, code, 0, meta), true);
        if (holdMs > 0) {
            SystemClock.sleep(holdMs);
            Sys.inject(keyEvent(down, SystemClock.uptimeMillis(), KeyEvent.ACTION_DOWN, code, 1, meta), true);
        }
        Sys.inject(keyEvent(down, SystemClock.uptimeMillis(), KeyEvent.ACTION_UP, code, 0, meta), true);
    }

    private static KeyEvent keyEvent(long down, long now, int action, int code, int repeat, int meta) {
        int flags = repeat > 0 ? KeyEvent.FLAG_LONG_PRESS : 0;
        return new KeyEvent(down, now, action, code, repeat, meta, KeyCharacterMap.VIRTUAL_KEYBOARD, 0, flags,
                InputDevice.SOURCE_KEYBOARD);
    }

    /** Types through a virtual keyboard. Returns false if a character has no key mapping. */
    static boolean typeKeys(String text) throws Exception {
        KeyEvent[] events = KeyCharacterMap.load(KeyCharacterMap.VIRTUAL_KEYBOARD).getEvents(text.toCharArray());
        if (events == null) {
            return false;
        }
        for (KeyEvent e : events) {
            Sys.inject(KeyEvent.changeTimeRepeat(e, SystemClock.uptimeMillis(), 0), true);
        }
        return true;
    }

    /**
     * Plays a gesture. Each pointer is a list of [timeMs, x, y] points; positions are interpolated between points.
     * A pointer touches down at its first point and lifts at its last one.
     */
    static void gesture(JSONArray pointers) throws Exception {
        int n = pointers.length();
        if (n == 0 || n > 10) {
            throw new OpError("bad_args", "手势需要 1 到 10 个触点");
        }
        long end = 0;
        for (int i = 0; i < n; i++) {
            JSONArray p = pointers.getJSONArray(i);
            end = Math.max(end, p.getJSONArray(p.length() - 1).getLong(0));
        }
        boolean[] down = new boolean[n];
        boolean[] done = new boolean[n];
        float[] x = new float[n];
        float[] y = new float[n];
        long start = SystemClock.uptimeMillis();
        long downTime = start;
        try {
            for (long t = 0; ; t = Math.min(end, SystemClock.uptimeMillis() - start)) {
                for (int i = 0; i < n; i++) {
                    JSONArray p = pointers.getJSONArray(i);
                    if (done[i] || t < p.getJSONArray(0).getLong(0)) {
                        continue;
                    }
                    position(p, down[i] ? t : p.getJSONArray(0).getLong(0), i, x, y);
                    if (!down[i]) {
                        down[i] = true;
                        if (count(down) == 1) {
                            downTime = SystemClock.uptimeMillis();
                        }
                        send(MotionEvent.ACTION_DOWN, i, down, x, y, downTime);
                    }
                }
                if (count(down) > 0 && t > 0) {
                    send(MotionEvent.ACTION_MOVE, -1, down, x, y, downTime);
                }
                for (int i = 0; i < n; i++) {
                    JSONArray p = pointers.getJSONArray(i);
                    if (down[i] && t >= p.getJSONArray(p.length() - 1).getLong(0)) {
                        send(MotionEvent.ACTION_UP, i, down, x, y, downTime);
                        down[i] = false;
                        done[i] = true;
                    }
                }
                if (t >= end) {
                    return;
                }
                SystemClock.sleep(STEP_MS);
            }
        } finally {
            if (count(down) > 0) {
                send(MotionEvent.ACTION_CANCEL, -1, down, x, y, downTime);
            }
        }
    }

    private static void position(JSONArray p, long t, int i, float[] x, float[] y) throws JSONException {
        int k = 0;
        while (k < p.length() - 1 && p.getJSONArray(k + 1).getLong(0) <= t) {
            k++;
        }
        JSONArray a = p.getJSONArray(k);
        x[i] = (float) a.getDouble(1);
        y[i] = (float) a.getDouble(2);
        if (k < p.length() - 1) {
            JSONArray b = p.getJSONArray(k + 1);
            float f = (float) (t - a.getLong(0)) / (b.getLong(0) - a.getLong(0));
            x[i] += (float) ((b.getDouble(1) - a.getDouble(1)) * f);
            y[i] += (float) ((b.getDouble(2) - a.getDouble(2)) * f);
        }
    }

    private static int count(boolean[] v) {
        int c = 0;
        for (boolean b : v) {
            c += b ? 1 : 0;
        }
        return c;
    }

    private static void send(int kind, int changed, boolean[] down, float[] x, float[] y, long downTime) throws Exception {
        int n = count(down);
        MotionEvent.PointerProperties[] props = new MotionEvent.PointerProperties[n];
        MotionEvent.PointerCoords[] coords = new MotionEvent.PointerCoords[n];
        int k = 0;
        int index = 0;
        for (int i = 0; i < down.length; i++) {
            if (!down[i]) {
                continue;
            }
            if (i == changed) {
                index = k;
            }
            props[k] = new MotionEvent.PointerProperties();
            props[k].id = i;
            props[k].toolType = MotionEvent.TOOL_TYPE_FINGER;
            coords[k] = new MotionEvent.PointerCoords();
            coords[k].x = x[i];
            coords[k].y = y[i];
            coords[k].pressure = 1;
            coords[k].size = 1;
            k++;
        }
        int action = kind;
        if (n > 1 && kind == MotionEvent.ACTION_DOWN) {
            action = MotionEvent.ACTION_POINTER_DOWN | (index << MotionEvent.ACTION_POINTER_INDEX_SHIFT);
        } else if (n > 1 && kind == MotionEvent.ACTION_UP) {
            action = MotionEvent.ACTION_POINTER_UP | (index << MotionEvent.ACTION_POINTER_INDEX_SHIFT);
        }
        MotionEvent e = MotionEvent.obtain(downTime, SystemClock.uptimeMillis(), action, n, props, coords, 0, 0, 1, 1, 0, 0,
                InputDevice.SOURCE_TOUCHSCREEN, 0);
        // Waiting for MOVE events would make fast swipes lag behind their timeline.
        boolean ok = Sys.inject(e, kind != MotionEvent.ACTION_MOVE);
        e.recycle();
        if (!ok && kind == MotionEvent.ACTION_DOWN) {
            throw new OpError("input_rejected", "系统没有接收这次触控，坐标可能在屏幕外");
        }
    }
}
