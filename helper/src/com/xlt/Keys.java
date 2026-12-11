package com.xlt;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.util.ArrayList;
import java.util.List;

/** The input device nodes that a hand can reach by accident: touchscreens and power buttons. */
final class Keys {
    final List<String> touch = new ArrayList<>();
    final List<String> power = new ArrayList<>();

    private Keys() {
    }

    static Keys find() {
        Keys k = new Keys();
        try {
            Process p = new ProcessBuilder("getevent", "-lp").redirectErrorStream(true).start();
            BufferedReader r = new BufferedReader(new InputStreamReader(p.getInputStream()));
            String line;
            String dev = "";
            while ((line = r.readLine()) != null) {
                if (line.startsWith("add device")) {
                    dev = line.substring(line.indexOf(": ") + 2).trim();
                    continue;
                }
                // Not every touchscreen declares INPUT_PROP_DIRECT, but every touchpad is a pointer device.
                if (line.contains("ABS_MT_POSITION_X")) {
                    k.touch.add(dev);
                } else if (line.contains("INPUT_PROP_POINTER")) {
                    k.touch.remove(dev);
                }
                if (line.contains("KEY_POWER ") && !k.power.contains(dev)) {
                    k.power.add(dev);
                }
            }
            p.waitFor();
        } catch (Exception e) {
            Main.log("getevent: " + e);
        }
        return k;
    }
}
