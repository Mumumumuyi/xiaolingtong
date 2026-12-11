package com.xlt;

import android.app.Application;
import android.app.Instrumentation;
import android.content.AttributionSource;
import android.content.Context;
import android.content.ContextWrapper;
import android.content.pm.ApplicationInfo;
import android.os.Build;
import android.os.IBinder;
import android.os.SystemClock;
import android.view.InputEvent;

import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;

/** Access to system services from a shell-uid app_process (approach adapted from scrcpy, Apache-2.0). */
final class Sys {
    static final String PKG = "com.android.shell";
    private static Context base;
    private static Ctx ctx;
    private static Object power;
    private static Method userActivity;
    private static Method injectInput;
    private static Object inputManager;

    /** Context that identifies itself as the shell package, so clipboard & co accept the calls. */
    private static final class Ctx extends ContextWrapper {
        Ctx(Context b) {
            super(b);
        }

        @Override
        public String getPackageName() {
            return PKG;
        }

        @Override
        public String getOpPackageName() {
            return PKG;
        }

        @Override
        public AttributionSource getAttributionSource() {
            return new AttributionSource.Builder(2000).setPackageName(PKG).build();
        }

        @Override
        public Context getApplicationContext() {
            return this;
        }

        @Override
        public Object getSystemService(String name) {
            Object s = super.getSystemService(name);
            if (s != null && (CLIPBOARD_SERVICE.equals(name) || ACTIVITY_SERVICE.equals(name))) {
                try {
                    Field f = s.getClass().getDeclaredField("mContext");
                    f.setAccessible(true);
                    f.set(s, this);
                } catch (ReflectiveOperationException e) {
                    Main.log("mContext patch: " + e);
                }
            }
            return s;
        }
    }

    private Sys() {
    }

    static void init() throws Exception {
        Class<?> at = Class.forName("android.app.ActivityThread");
        Constructor<?> c = at.getDeclaredConstructor();
        c.setAccessible(true);
        Object thread = c.newInstance();
        set(at, thread, "sCurrentActivityThread", thread);
        set(at, thread, "mSystemThread", true);
        if (Build.VERSION.SDK_INT >= 31) {
            try {
                Class<?> cc = Class.forName("android.app.ConfigurationController");
                Constructor<?> k = cc.getDeclaredConstructor(Class.forName("android.app.ActivityThreadInternal"));
                k.setAccessible(true);
                set(at, thread, "mConfigurationController", k.newInstance(thread));
            } catch (Throwable t) {
                Main.log("configuration controller: " + t);
            }
        }
        base = (Context) at.getDeclaredMethod("getSystemContext").invoke(thread);
        ctx = new Ctx(base);
        try {
            Class<?> abd = Class.forName("android.app.ActivityThread$AppBindData");
            Constructor<?> k = abd.getDeclaredConstructor();
            k.setAccessible(true);
            Object data = k.newInstance();
            ApplicationInfo ai = new ApplicationInfo();
            ai.packageName = PKG;
            set(abd, data, "appInfo", ai);
            set(at, thread, "mBoundApplication", data);
            set(at, thread, "mInitialApplication", Instrumentation.newApplication(Application.class, ctx));
        } catch (Throwable t) {
            Main.log("app info: " + t);
        }
        power = service("power", "android.os.IPowerManager");
    }

    private static void set(Class<?> c, Object o, String name, Object v) throws ReflectiveOperationException {
        Field f = c.getDeclaredField(name);
        f.setAccessible(true);
        f.set(o, v);
    }

    static Context context() {
        return ctx;
    }

    static Object service(String name, String iface) throws ReflectiveOperationException {
        IBinder b = (IBinder) Class.forName("android.os.ServiceManager").getMethod("getService", String.class).invoke(null, name);
        return Class.forName(iface + "$Stub").getMethod("asInterface", IBinder.class).invoke(null, b);
    }

    static boolean interactive() {
        try {
            if (Build.VERSION.SDK_INT >= 34) {
                return (boolean) power.getClass().getMethod("isDisplayInteractive", int.class).invoke(power, 0);
            }
            return (boolean) power.getClass().getMethod("isInteractive").invoke(power);
        } catch (ReflectiveOperationException e) {
            return true;
        }
    }

    /** Resets the screen timeout, without touching any global setting. */
    static void keepAwake() {
        try {
            long now = SystemClock.uptimeMillis();
            if (Build.VERSION.SDK_INT >= 31) {
                if (userActivity == null) {
                    userActivity = power.getClass().getMethod("userActivity", int.class, long.class, int.class, int.class);
                }
                userActivity.invoke(power, 0, now, 0, 0);
            } else {
                if (userActivity == null) {
                    userActivity = power.getClass().getMethod("userActivity", long.class, int.class, int.class);
                }
                userActivity.invoke(power, now, 0, 0);
            }
        } catch (ReflectiveOperationException e) {
            Main.log("userActivity: " + e);
        }
    }

    static synchronized boolean inject(InputEvent ev, boolean wait) throws Exception {
        if (injectInput == null) {
            inputManager = ctx.getSystemService(Context.INPUT_SERVICE);
            injectInput = android.hardware.input.InputManager.class.getMethod("injectInputEvent", InputEvent.class, int.class);
        }
        try {
            return (boolean) injectInput.invoke(inputManager, ev, wait ? 2 : 0);
        } catch (java.lang.reflect.InvocationTargetException e) {
            if (e.getCause() instanceof SecurityException) {
                throw new OpError("input_denied", "系统拒绝注入触控，请在开发者选项里打开「USB 调试（安全设置）」后重试");
            }
            throw e;
        }
    }
}
