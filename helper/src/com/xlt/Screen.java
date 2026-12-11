package com.xlt;

import android.os.Build;
import android.os.IBinder;
import android.os.Process;
import android.os.SystemClock;
import android.system.ErrnoException;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructPollfd;
import android.view.KeyEvent;

import java.io.FileDescriptor;
import java.io.IOException;
import java.io.OutputStream;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.ArrayList;
import java.util.List;

/**
 * "Screen off, phone still working" mode: the panel is powered down while Android keeps running as if the display
 * was on. The touchscreen and the power button are grabbed, so touches go nowhere and the power button leaves the
 * mode without putting the phone to sleep, which would lock it.
 *
 * If this process dies, the kernel ends the grabs and a second process (see {@link #guard}) lights the panel again.
 */
final class Screen {
    private static final int EVIOCGRAB = 0x40044590;
    private static final short KEY_POWER = 116;
    private static Class<?> displayControl;
    private static boolean off;
    private static boolean touchLocked;
    private static String lastExit = "";
    private static final List<FileDescriptor> grabbed = new ArrayList<>();
    private static java.lang.Process guard;

    private Screen() {
    }

    static synchronized boolean isOff() {
        return off;
    }

    static synchronized String lastExit() {
        return lastExit;
    }

    static synchronized boolean touchLocked() {
        return touchLocked;
    }

    static synchronized void turnOff(boolean lockTouch) throws Exception {
        if (!Sys.interactive()) {
            wake();
        }
        startGuard();
        releaseInput();
        if (lockTouch) {
            grabInput();
        }
        if (!setPanel(false)) {
            releaseInput();
            setPanel(true); // a phone with two panels may have switched off only one
            stopGuard();
            throw new OpError("unsupported", "这台手机不支持单独关闭屏幕");
        }
        if (!off) {
            off = true;
            lastExit = "";
            Thread t = new Thread(Screen::watch, "screen-watch");
            t.setDaemon(true);
            t.start();
        }
    }

    /** Lights the panel and frees the input devices. Safe to repeat. Returns false if the panel stayed dark. */
    static synchronized boolean turnOn(String reason) {
        releaseInput();
        boolean was = off;
        off = false;
        if (was) {
            lastExit = reason;
        }
        for (int i = 0; i < 3; i++) {
            if (setPanel(true)) {
                stopGuard();
                return true;
            }
            SystemClock.sleep(100);
        }
        return false;
    }

    static void wake() throws Exception {
        Input.key(KeyEvent.KEYCODE_WAKEUP, 0, 0);
        for (int i = 0; i < 20 && !Sys.interactive(); i++) {
            SystemClock.sleep(50);
        }
    }

    private static void watch() {
        int tick = 0;
        while (true) {
            boolean pressed = pollPower();
            synchronized (Screen.class) {
                if (!off) {
                    return;
                }
                if (pressed) {
                    turnOn("power_button");
                    return;
                }
                if (!Sys.interactive()) {
                    // Something put the phone to sleep anyway: give it back, lit and touchable.
                    try {
                        wake();
                    } catch (Exception e) {
                        Main.log("wake: " + e);
                    }
                    turnOn("power_button");
                    return;
                }
            }
            if (tick++ % 20 == 0) {
                Sys.keepAwake();
            }
        }
    }

    /** Starts the process that lights the panel should this one die, and waits until it is ready. */
    private static void startGuard() throws Exception {
        if (guard != null) {
            return;
        }
        ProcessBuilder b = new ProcessBuilder("app_process", "/", Main.class.getName(), "--guard", Main.name());
        b.environment().put("CLASSPATH", System.getProperty("java.class.path"));
        b.redirectErrorStream(true);
        java.lang.Process p = b.start();
        StringBuilder said = new StringBuilder();
        int c;
        while ((c = p.getInputStream().read()) != -1) {
            said.append((char) c);
            if (said.indexOf("guarding") >= 0) {
                guard = p;
                return;
            }
        }
        throw new OpError("guard_failed", "无法启动亮屏保护进程，为安全起见没有熄屏");
    }

    private static void stopGuard() {
        if (guard != null) {
            try (OutputStream o = guard.getOutputStream()) {
                o.write(1); // the panel is lit, nothing left to do
            } catch (IOException e) {
                Main.log("guard: " + e);
            }
            guard = null;
        }
    }

    /** Body of the second process: its input ends when the first one dies. */
    static void guard() throws Exception {
        try {
            Os.setsid();
        } catch (ErrnoException e) {
            Main.log("setsid: " + e);
        }
        System.out.println("guarding");
        if (Build.VERSION.SDK_INT >= 34) {
            displayControl(); // loading it takes a while, so do it before it is needed
        }
        if (System.in.read() == -1) {
            for (int i = 0; i < 10 && !setPanel(true); i++) {
                SystemClock.sleep(200);
            }
        }
        System.exit(0);
    }

    private static boolean setPanel(boolean on) {
        try {
            Class<?> sc = Class.forName("android.view.SurfaceControl");
            List<IBinder> tokens = new ArrayList<>();
            if (Build.VERSION.SDK_INT >= 29) {
                Class<?> owner = sc;
                if (Build.VERSION.SDK_INT >= 34) {
                    owner = displayControl();
                }
                long[] ids = (long[]) owner.getMethod("getPhysicalDisplayIds").invoke(null);
                for (long id : ids) {
                    tokens.add((IBinder) owner.getMethod("getPhysicalDisplayToken", long.class).invoke(null, id));
                }
            } else {
                tokens.add((IBinder) sc.getMethod("getBuiltInDisplay", int.class).invoke(null, 0));
            }
            Method m = sc.getMethod("setDisplayPowerMode", IBinder.class, int.class);
            for (IBinder t : tokens) {
                m.invoke(null, t, on ? 2 : 0);
            }
            return !tokens.isEmpty();
        } catch (Throwable t) {
            Main.log("panel power: " + t);
            return false;
        }
    }

    /** Since Android 14 these methods are in a class that lives in services.jar. */
    private static Class<?> displayControl() throws Exception {
        if (displayControl != null) {
            return displayControl; // its native library can only be loaded once per process
        }
        Class<?> factory = Class.forName("com.android.internal.os.ClassLoaderFactory");
        ClassLoader cl = (ClassLoader) factory.getDeclaredMethod("createClassLoader", String.class, String.class, String.class,
                ClassLoader.class, int.class, boolean.class, String.class).invoke(null, System.getenv("SYSTEMSERVERCLASSPATH"), null, null,
                ClassLoader.getSystemClassLoader(), 0, true, null);
        Class<?> dc = cl.loadClass("com.android.server.display.DisplayControl");
        Method load = Runtime.class.getDeclaredMethod("loadLibrary0", Class.class, String.class);
        load.setAccessible(true);
        load.invoke(Runtime.getRuntime(), dc, "android_servers");
        displayControl = dc;
        return dc;
    }

    private static void grabInput() {
        Keys keys = Keys.find();
        boolean all = !keys.touch.isEmpty();
        for (String path : keys.touch) {
            all &= grab(path);
        }
        touchLocked = all;
        for (String path : keys.power) {
            if (!keys.touch.contains(path) && !grab(path)) {
                Main.log("power button not grabbed: pressing it will lock the phone"); // the watcher still wakes it
            }
        }
    }

    private static boolean grab(String path) {
        FileDescriptor fd = null;
        try {
            // SELinux only lets the shell user open input devices read-only, which is enough to grab them.
            fd = Os.open(path, OsConstants.O_RDONLY, 0);
            if (grab(fd)) {
                grabbed.add(fd);
                fd = null;
                return true;
            }
        } catch (ErrnoException e) {
            Main.log(path + ": " + e.getMessage());
        } finally {
            close(fd);
        }
        return false;
    }

    private static boolean grab(FileDescriptor fd) {
        // The kernel only checks that the argument is non-zero; both variants pass a non-null pointer.
        for (Method m : Os.class.getDeclaredMethods()) {
            if (!m.getName().equals("ioctlInt")) {
                continue;
            }
            try {
                m.setAccessible(true);
                if (m.getParameterTypes().length == 2) {
                    m.invoke(null, fd, EVIOCGRAB);
                } else {
                    Object ref = m.getParameterTypes()[2].getConstructor(int.class).newInstance(1);
                    m.invoke(null, fd, EVIOCGRAB, ref);
                }
                return true;
            } catch (InvocationTargetException e) {
                Main.log("grab: " + e.getCause());
            } catch (ReflectiveOperationException e) {
                Main.log("grab: " + e);
            }
        }
        return false;
    }

    /** Waits up to 200 ms for events of the grabbed devices. Returns true if the power button was pressed. */
    private static boolean pollPower() {
        StructPollfd[] fds;
        synchronized (Screen.class) {
            fds = new StructPollfd[grabbed.size()];
            for (int i = 0; i < fds.length; i++) {
                fds[i] = new StructPollfd();
                fds[i].fd = grabbed.get(i);
                fds[i].events = (short) OsConstants.POLLIN;
            }
        }
        if (fds.length == 0) {
            SystemClock.sleep(200);
            return false;
        }
        boolean pressed = false;
        try {
            if (Os.poll(fds, 200) > 0) {
                int head = Process.is64Bit() ? 16 : 8; // struct timeval in front of type, code and value
                ByteBuffer buf = ByteBuffer.allocate((head + 8) * 64).order(ByteOrder.nativeOrder());
                boolean gone = false;
                for (StructPollfd f : fds) {
                    if ((f.revents & OsConstants.POLLIN) == 0) {
                        gone |= f.revents != 0;
                        continue;
                    }
                    buf.clear();
                    int n = Os.read(f.fd, buf);
                    for (int o = 0; o + head + 8 <= n; o += head + 8) {
                        pressed |= buf.getShort(o + head) == 1 && buf.getShort(o + head + 2) == KEY_POWER && buf.getInt(o + head + 4) == 1;
                    }
                }
                if (gone) {
                    SystemClock.sleep(200); // an unplugged device reports an error at once, every time
                }
            }
        } catch (ErrnoException | IOException e) {
            // The devices were released or unplugged in the meantime.
            SystemClock.sleep(200);
        }
        return pressed;
    }

    private static void releaseInput() {
        for (FileDescriptor fd : grabbed) {
            close(fd);
        }
        grabbed.clear();
        touchLocked = false;
    }

    private static void close(FileDescriptor fd) {
        if (fd != null) {
            try {
                Os.close(fd);
            } catch (ErrnoException e) {
                Main.log("close: " + e);
            }
        }
    }
}
