package com.xlt;

import android.app.KeyguardManager;
import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Point;
import android.graphics.Rect;
import android.hardware.display.DisplayManager;
import android.os.Build;
import android.os.IBinder;
import android.view.Display;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;

/** On-demand screenshots, scaled and compressed on the phone so that little data crosses the link. */
final class Shot {
    private Shot() {
    }

    static Display display() {
        return ((DisplayManager) Sys.context().getSystemService("display")).getDisplay(0);
    }

    @SuppressWarnings("deprecation")
    static Point size() {
        Point p = new Point();
        display().getRealSize(p);
        return p;
    }

    static byte[] take(JSONObject a, JSONObject out) throws Exception {
        Point size = size();
        Rect crop = null;
        if (a.has("crop")) {
            JSONArray c = a.getJSONArray("crop");
            crop = new Rect(c.getInt(0), c.getInt(1), c.getInt(2), c.getInt(3));
            if (!crop.intersect(0, 0, size.x, size.y)) {
                throw new OpError("bad_args", "裁剪区域在屏幕外");
            }
        }
        Bitmap bmp = null;
        String via = "surface";
        if (Build.VERSION.SDK_INT >= 31 && Build.VERSION.SDK_INT <= 33) {
            try {
                bmp = capture(out);
            } catch (Throwable t) {
                Main.log("captureDisplay: " + (t.getCause() != null ? t.getCause() : t));
            }
        }
        if (bmp == null) {
            via = "uiautomation";
            try {
                bmp = Ui.screenshot();
            } catch (OpError e) {
                Main.log(e.getMessage());
            }
        }
        if (bmp == null) {
            via = "screencap";
            try (InputStream in = new ProcessBuilder("screencap", "-p").start().getInputStream()) {
                bmp = BitmapFactory.decodeStream(in);
            }
        }
        if (bmp == null) {
            boolean locked = ((KeyguardManager) Sys.context().getSystemService(Context.KEYGUARD_SERVICE)).isKeyguardLocked();
            throw new OpError(locked ? "locked" : "screenshot_failed",
                    locked ? "手机已锁屏，锁屏画面受系统保护，无法截图。请让用户先解锁（handoff）" : "截图失败");
        }
        if (bmp.getConfig() == Bitmap.Config.HARDWARE) {
            bmp = bmp.copy(Bitmap.Config.ARGB_8888, false);
        }
        if (crop != null) {
            bmp = Bitmap.createBitmap(bmp, crop.left, crop.top, crop.width(), crop.height());
        }
        int w = bmp.getWidth();
        int h = bmp.getHeight();
        int max = a.optInt("max", 0);
        if (max > 0 && Math.max(w, h) > max) {
            float s = (float) max / Math.max(w, h);
            bmp = Bitmap.createScaledBitmap(bmp, Math.max(1, Math.round(w * s)), Math.max(1, Math.round(h * s)), true);
        }
        boolean png = "png".equals(a.optString("format"));
        ByteArrayOutputStream os = new ByteArrayOutputStream(256 * 1024);
        bmp.compress(png ? Bitmap.CompressFormat.PNG : Bitmap.CompressFormat.JPEG, a.optInt("quality", 80), os);
        out.put("width", bmp.getWidth());
        out.put("height", bmp.getHeight());
        out.put("screen_width", size.x);
        out.put("screen_height", size.y);
        out.put("offset_x", crop == null ? 0 : crop.left);
        out.put("offset_y", crop == null ? 0 : crop.top);
        out.put("scale", (double) w / bmp.getWidth());
        out.put("via", via);
        return os.toByteArray();
    }

    /** Android 12 to 13: ask SurfaceFlinger directly, which needs no UiAutomation connection. */
    private static Bitmap capture(JSONObject out) throws Exception {
        Class<?> sc = Class.forName("android.view.SurfaceControl");
        IBinder token = (IBinder) sc.getMethod("getInternalDisplayToken").invoke(null);
        Class<?> builder = Class.forName("android.view.SurfaceControl$DisplayCaptureArgs$Builder");
        Object args = builder.getMethod("build").invoke(builder.getConstructor(IBinder.class).newInstance(token));
        Object buf = sc.getMethod("captureDisplay", Class.forName("android.view.SurfaceControl$DisplayCaptureArgs")).invoke(null, args);
        if (buf == null) {
            return null;
        }
        out.put("secure", (boolean) buf.getClass().getMethod("containsSecureLayers").invoke(buf));
        return (Bitmap) buf.getClass().getMethod("asBitmap").invoke(buf);
    }
}
