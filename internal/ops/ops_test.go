package ops

import (
	"reflect"
	"strings"
	"testing"

	"xiaolingtong/internal/device"
)

func TestTableIsConsistent(t *testing.T) {
	known := map[string]bool{}
	for _, g := range groups {
		known[g.name] = true
	}
	seen := map[string]bool{}
	for _, o := range table {
		if seen[o.Name] {
			t.Errorf("%s is defined twice", o.Name)
		}
		seen[o.Name] = true
		if !known[o.Group] || o.Run == nil || o.Summary == "" {
			t.Errorf("%s is incomplete", o.Name)
		}
		for _, p := range o.Params {
			if p.Desc == "" || p.Type == "" {
				t.Errorf("%s.%s is incomplete", o.Name, p.Name)
			}
			if p.Default != nil {
				if _, err := convert(&p, p.Default); err != nil {
					t.Errorf("%s: default: %v", o.Name, err)
				}
			}
		}
		// Every documented example must parse.
		for _, e := range o.Examples {
			name, args, err := parseStep(e)
			if err == nil {
				_, err = Find(name).Prepare(args)
			}
			if err != nil || name != o.Name {
				t.Errorf("%s: example %q: %v", o.Name, e, err)
			}
		}
	}
	for a, n := range aliases {
		if seen[a] || !seen[n] {
			t.Errorf("alias %s -> %s", a, n)
		}
	}
}

func TestParseArgs(t *testing.T) {
	for _, c := range []struct {
		line string
		want map[string]any
	}{
		{`type "你好 世界" --into '#name' --enter`, map[string]any{"text": "你好 世界", "into": "#name", "enter": true}},
		{`type --text=--x`, map[string]any{"text": "--x"}},
		{`type -- --x`, map[string]any{"text": "--x"}},
		{`shell ls -la --color /sdcard`, map[string]any{"command": "ls -la --color /sdcard"}},
		{`batch "tap a" "tap b"`, map[string]any{"steps": []any{"tap a", "tap b"}}},
	} {
		w, err := SplitWords(c.line)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Find(w[0]).ParseArgs(w[1:])
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v %v, want %v", c.line, got, err, c.want)
		}
	}
	if _, err := Find("tap").ParseArgs([]string{"a", "--nope"}); err == nil {
		t.Error("unknown option accepted")
	}
}

func TestPrepare(t *testing.T) {
	o := Find("tap")
	got, err := o.Prepare(map[string]any{"target": "a", "count": "2"})
	if err != nil || got["count"] != 2.0 || got["hold"] != 0.0 {
		t.Errorf("%v %v", got, err)
	}
	for _, in := range []map[string]any{{}, {"target": "a", "count": 1.5}, {"target": "a", "x": 1.0}} {
		if _, err := o.Prepare(in); err == nil {
			t.Errorf("%v accepted", in)
		}
	}
}

func node(ref, cls, text, desc string, win int, flags ...string) device.Node {
	return device.Node{Ref: ref, Class: cls, Text: text, Desc: desc, Window: win, Flags: flags}
}

func TestMatch(t *testing.T) {
	tree := &device.Tree{Windows: []device.Window{{Type: "app"}, {Type: "system"}}, Nodes: []device.Node{
		node("e1", "TextView", "登录后可以查看", "", 0),
		node("e2", "Button", "登录", "", 0, "clickable"),
		node("e3", "TextView", "登录", "", 1),
		node("e4", "LinearLayout", "蓝牙 | 已关闭", "", 0, "clickable"),
		node("e5", "Button", "删除", "", 0, "clickable"),
		node("e6", "Button", "删除", "", 0, "clickable"),
	}}
	tree.Nodes[1].ID = "btn_login"
	for target, want := range map[string]string{"登录": "e2", "#btn_login": "e2", "e3": "e3", "登录后": "e1", "蓝牙": "e4", "=登录后可以查看": "e1",
		"删除": "e5 e6", ".linearlayout": "e4", "没有": "", "e99": ""} {
		var got []string
		for _, n := range match(tree, target) {
			got = append(got, n.Ref)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, want %s", target, got, want)
		}
	}
}

func TestDangerousShellCommands(t *testing.T) {
	for _, s := range []string{"reboot", "svc power shutdown", "su -c 'reboot recovery'", "setprop sys.powerctl shutdown", "ls; /system/bin/reboot"} {
		if !reCritical.MatchString(s) {
			t.Errorf("%q not caught", s)
		}
	}
	for _, s := range []string{"rm -rf /sdcard/x", "rm -f -r a", "pm clear com.a", "cmd package uninstall com.a"} {
		if !reRisky.MatchString(s) {
			t.Errorf("%q not caught", s)
		}
	}
	for _, s := range []string{"ls /sdcard", "getprop ro.boot.bootreason", "dumpsys power", "cat /proc/cmdline", "rm /sdcard/a.txt", "input keyevent 4"} {
		if reCritical.MatchString(s) || reRisky.MatchString(s) {
			t.Errorf("%q wrongly caught", s)
		}
	}
}

func TestTypedTextIsNotLogged(t *testing.T) {
	if s := describe(Find("type"), map[string]any{"text": "hunter2", "into": "#pwd"}); strings.Contains(s, "hunter2") {
		t.Error(s)
	}
}

func TestPausedListNamesRealOperations(t *testing.T) {
	for n := range whilePaused {
		if Find(n) == nil || (Find(n).Danger != Safe) {
			t.Errorf("%s", n)
		}
	}
	for _, n := range []string{"shell", "tap", "install", "clipboard", "blackout", "batch"} {
		if whilePaused[n] {
			t.Errorf("%s is allowed while the user has taken over", n)
		}
	}
}

func TestKeys(t *testing.T) {
	for s, want := range map[string][2]int{"back": {4, 0}, "ctrl+a": {29, 0x3000}, "KEYCODE_HOME": {3, 0}, "187": {187, 0}, "volume-up": {24, 0}} {
		c, m, err := parseKey(s)
		if err != nil || c != want[0] || m != want[1] {
			t.Errorf("%s: %d %x %v", s, c, m, err)
		}
	}
	if _, _, err := parseKey("nope"); err == nil {
		t.Error("unknown key accepted")
	}
}
