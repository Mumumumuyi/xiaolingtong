package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"xiaolingtong/internal/adb"
	"xiaolingtong/internal/device"
)

// Commands that stop the phone or wipe it. The check catches accidents; it is not a sandbox.
var reCritical = regexp.MustCompile(`(?i)(^|[\s;&|(/"'])(reboot|shutdown|poweroff|halt|recovery)\b|\bsvc\s+power\s+(reboot|shutdown)|sys\.powerctl|MASTER_CLEAR|FACTORY_RESET|wipe[-_ ]?data|\bctl\.(stop|restart)\b|\bstop\s+adbd|\bmkfs|\bdd\s+.*of=/dev/block`)
var reRisky = regexp.MustCompile(`(?i)\brm\s+(-\w+\s+)*-\w*r|\bpm\s+(clear|uninstall)|package\s+(clear|uninstall)|\bpm\s+trim-caches`)

func init() {
	register(
		&Op{Name: "logs", Group: "开发", Core: true, Summary: "读取应用或系统日志（logcat）", Timeout: 2 * time.Minute,
			Params: []Param{
				{Name: "app", Type: "string", Desc: "只看这个应用（包名或名字）", Pos: true},
				{Name: "lines", Type: "int", Desc: "最多返回多少行", Default: 200.0},
				{Name: "level", Type: "string", Desc: "最低级别", Enum: []string{"V", "D", "I", "W", "E", "F"}, Default: "V"},
				{Name: "grep", Type: "string", Desc: "只保留匹配这个正则的行"},
				{Name: "since", Type: "string", Desc: "只看最近多久，例如 30s、5m"},
				{Name: "wait_for", Type: "string", Desc: "一直等到出现匹配这个正则的新日志"}},
			Examples: []string{"xlt logs com.example.app --level W --since 2m", "xlt logs --wait-for 'login ok' --timeout 30"},
			Run:      logs},
		&Op{Name: "crashes", Group: "开发", Core: true, Summary: "查看最近的闪退和无响应（含堆栈）",
			Params: []Param{
				{Name: "app", Type: "string", Desc: "只看这个应用", Pos: true},
				{Name: "count", Type: "int", Desc: "最多返回几次", Default: 3.0}},
			Run: crashes},
		&Op{Name: "shell", Group: "开发", Core: true, Summary: "在手机上执行 shell 命令", Timeout: 10 * time.Minute,
			Detail:   "其它功能没有覆盖到的都可以用它。关机、重启、恢复出厂等命令会被拦下要求确认。",
			Params:   []Param{{Name: "command", Type: "string", Desc: "命令", Required: true, Pos: true, Rest: true}},
			Examples: []string{"xlt shell getprop ro.product.model", "xlt shell 'dumpsys battery | grep level'"},
			Run: func(c *Call) (*Result, error) {
				cmd := c.str("command")
				if reCritical.MatchString(cmd) {
					if err := c.allow(Critical, "这条命令"); err != nil {
						return nil, err
					}
				} else if reRisky.MatchString(cmd) {
					if err := c.allow(Risky, "这条命令"); err != nil {
						return nil, err
					}
				}
				r, err := c.D.Shell(c, cmd)
				if err != nil {
					return nil, err
				}
				s := strings.TrimRight(r.Stdout, "\r\n")
				if r.Stderr != "" {
					s += "\n[stderr] " + strings.TrimRight(r.Stderr, "\r\n")
				}
				if r.ExitCode != 0 {
					s += fmt.Sprintf("\n[退出码 %d]", r.ExitCode)
				}
				return &Result{Text: strings.TrimLeft(s, "\n"), Data: map[string]any{"stdout": r.Stdout, "stderr": r.Stderr, "exit_code": r.ExitCode}}, nil
			}},
		&Op{Name: "push", Group: "开发", Summary: "把电脑上的文件或文件夹传到手机", Timeout: 30 * time.Minute,
			Params: []Param{
				{Name: "local", Type: "string", Desc: "电脑上的绝对路径", Required: true, Pos: true},
				{Name: "remote", Type: "string", Desc: "手机上的路径；以 / 结尾表示放进这个文件夹", Pos: true, Default: "/sdcard/Download/"}},
			Examples: []string{"xlt push D:/a.jpg /sdcard/DCIM/"},
			Run:      push},
		&Op{Name: "pull", Group: "开发", Summary: "把手机上的文件取到电脑", Timeout: 30 * time.Minute,
			Params: []Param{
				{Name: "remote", Type: "string", Desc: "手机上的文件", Required: true, Pos: true},
				{Name: "local", Type: "string", Desc: "电脑上的绝对路径；不填则存到小灵通数据目录", Pos: true}},
			Examples: []string{"xlt pull /sdcard/DCIM/a.jpg D:/a.jpg"},
			Run: func(c *Call) (*Result, error) {
				remote, local := c.str("remote"), c.str("local")
				if local == "" {
					local = filepath.Join(c.App.Dir, "files", path.Base(remote))
				} else if !filepath.IsAbs(local) {
					return nil, bad("local 需要绝对路径")
				}
				if st, err := os.Stat(local); err == nil && st.IsDir() {
					local = filepath.Join(local, path.Base(remote))
				}
				if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
					return nil, err
				}
				t, err := c.D.Transport()
				if err != nil {
					return nil, err
				}
				// Write beside the target first, so a failed transfer never damages an existing file.
				f, err := os.CreateTemp(filepath.Dir(local), ".xlt-*")
				if err != nil {
					return nil, err
				}
				tmp := f.Name()
				n, err := adb.Pull(c, t, remote, f)
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				if err == nil {
					err = os.Rename(tmp, local)
				}
				if err != nil {
					os.Remove(tmp)
					return nil, device.Errf("pull_failed", "取文件失败：%v", err)
				}
				return &Result{Text: fmt.Sprintf("已保存到 %s（%s）", local, size(n)), Data: map[string]any{"path": local, "bytes": n}}, nil
			}},
		&Op{Name: "files", Group: "开发", Summary: "列出手机上的文件",
			Params: []Param{{Name: "path", Type: "string", Desc: "文件夹", Pos: true, Default: "/sdcard/"}},
			Run: func(c *Call) (*Result, error) {
				s, err := c.D.Sh(c, "ls -la "+adb.Quote(c.str("path")))
				return &Result{Text: s, Data: s}, err
			}},
		&Op{Name: "forward", Group: "开发", Summary: "端口转发：在电脑上访问手机的端口",
			Params:   portParams("手机端口，或 localabstract:名字", "电脑端口；不填则自动选择"),
			Examples: []string{"xlt forward add 8080", "xlt forward list"},
			Run: func(c *Call) (*Result, error) {
				t, err := c.D.Transport()
				if err != nil {
					return nil, err
				}
				switch c.str("action") {
				case "add":
					local := "tcp:0"
					if c.has("local") {
						local = port(c.str("local"))
					}
					if c.str("port") == "" {
						return nil, bad("forward add 需要手机端口")
					}
					p, err := adb.Forward(c, t, local, port(c.str("port")))
					if err != nil {
						if strings.Contains(err.Error(), "rebind") {
							return nil, device.Errf("port_in_use", "电脑端口 %s 已经有转发，可能是别的程序在用。换一个，或不填 --local 自动选择", c.str("local"))
						}
						return nil, err
					}
					return &Result{Text: fmt.Sprintf("电脑 127.0.0.1:%s → 手机 %s", p, c.str("port")), Data: map[string]any{"local_port": p}}, nil
				case "remove":
					if c.str("port") == "" {
						return nil, bad("forward remove 需要电脑端口")
					}
					return text("已移除"), adb.RemoveForward(c, t, port(c.str("port")))
				}
				s, err := adb.Host(c, "host:list-forward")
				if err != nil {
					return nil, err
				}
				var l []string
				for _, x := range strings.Split(strings.TrimSpace(s), "\n") {
					f := strings.Fields(x)
					if len(f) == 3 && c.D.HasSerial(f[0]) {
						l = append(l, f[1]+" → "+f[2])
					}
				}
				return listResult(l, "没有端口转发"), nil
			}},
		&Op{Name: "reverse", Group: "开发", Summary: "反向转发：让手机访问电脑的端口（连本机开发服务器）",
			Params:   portParams("手机上使用的端口", "电脑端口；不填则相同"),
			Examples: []string{"xlt reverse add 3000", "xlt reverse add 8081 --local 35001", "xlt reverse list"},
			Run: func(c *Call) (*Result, error) {
				t, err := c.D.Transport()
				if err != nil {
					return nil, err
				}
				list, err := adb.Reverses(c, t)
				if err != nil {
					return nil, err
				}
				remote := c.str("port")
				switch c.str("action") {
				case "add":
					if remote == "" {
						return nil, bad("reverse add 需要端口")
					}
					local := remote
					if c.has("local") {
						local = c.str("local")
					}
					same := false
					for _, x := range strings.Split(list, "\n") {
						if f := strings.Fields(x); len(f) == 3 && f[1] == port(remote) {
							if same = f[2] == port(local); !same && !c.confirmed {
								return nil, device.Errf("port_in_use", "手机端口 %s 已经转发到 %s，可能是别的程序在用。换一个端口，或加 --confirm 覆盖", remote, f[2])
							}
						}
					}
					if err := adb.Reverse(c, t, port(remote), port(local), same || c.confirmed); err != nil {
						return nil, err
					}
					return text("手机 127.0.0.1:%s → 电脑 %s", remote, local), nil
				case "remove":
					if remote == "" {
						return nil, bad("reverse remove 需要端口")
					}
					return text("已移除"), adb.RemoveReverse(c, t, port(remote))
				}
				var l []string
				for _, x := range strings.Split(strings.TrimSpace(list), "\n") {
					if f := strings.Fields(x); len(f) == 3 {
						l = append(l, "手机 "+f[1]+" → 电脑 "+f[2])
					}
				}
				return listResult(l, "没有反向转发"), nil
			}},
		&Op{Name: "webviews", Group: "开发", Summary: "列出可调试的网页（Chrome、WebView），并给出 DevTools 地址",
			Detail: "应用需要开启 WebView 调试（debug 版默认开启）。返回的 ws 地址可直接用 Chrome DevTools 协议连接。",
			Run:    webviews},
		&Op{Name: "perf", Group: "开发", Summary: "查看应用的内存、CPU、掉帧，以及手机温度和电量",
			Params: []Param{{Name: "app", Type: "string", Desc: "包名或名字；不填则看前台应用", Pos: true}},
			Run:    perf},
		&Op{Name: "info", Group: "开发", Summary: "手机的型号、系统、屏幕、电量、存储、网络",
			Run: func(c *Call) (*Result, error) {
				st, err := c.D.State(c)
				if err != nil {
					return nil, err
				}
				s, err := c.D.Sh(c, `echo abi=$(getprop ro.product.cpu.abi); echo density=$(wm density | tail -1 | grep -oE '[0-9]+$'); `+
					`echo battery=$(dumpsys battery | grep -m1 -E '^ *level:' | grep -oE '[0-9]+'); echo temp=$(dumpsys battery | grep -m1 temperature | grep -oE '[0-9]+'); `+
					`echo disk=$(df -h /data | tail -1 | awk '{print $4" 可用 / "$2}'); echo ip=$(ip -f inet addr show wlan0 2>/dev/null | grep -oE 'inet [0-9.]+' | cut -d' ' -f2); `+
					`echo locale=$(getprop persist.sys.locale)`)
				if err != nil {
					return nil, err
				}
				d := map[string]any{"id": c.D.ID, "name": c.D.Name, "android": c.D.Android, "sdk": c.D.SDK, "links": c.D.Links(), "state": st}
				for _, l := range strings.Split(s, "\n") {
					if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
						d[k] = v
					}
				}
				temp, _ := strconv.ParseFloat(fmt.Sprint(d["temp"]), 64)
				d["temp"] = temp / 10
				t := fmt.Sprintf("%s（%s）\nAndroid %s，SDK %s，%s\n屏幕 %dx%d，密度 %s，亮屏 %t，锁定 %t，熄屏操控 %t\n电量 %s%%，温度 %.1f°C，存储 %s\nIP %s，语言 %s\n连接 %s",
					c.D.Name, c.D.ID, c.D.Android, c.D.SDK, d["abi"], st.Width, st.Height, d["density"], st.Interactive, st.Locked, st.ScreenOffMode,
					d["battery"], temp/10, d["disk"], d["ip"], d["locale"], strings.Join(c.D.Links(), "、"))
				return &Result{Text: t, Data: d}, nil
			}},
		&Op{Name: "reboot", Group: "开发", Danger: Critical, Summary: "重启手机（总是需要确认）",
			Run: func(c *Call) (*Result, error) {
				t, err := c.D.Transport()
				if err != nil {
					return nil, err
				}
				conn, err := adb.Open(c, t, "reboot:")
				if err != nil {
					return nil, err
				}
				conn.Close()
				return text("手机正在重启"), nil
			}},
	)
}

func portParams(p, local string) []Param {
	return []Param{
		{Name: "action", Type: "string", Desc: "list 查看，add 添加，remove 移除", Pos: true, Enum: []string{"list", "add", "remove"}, Default: "list"},
		{Name: "port", Type: "string", Desc: p, Pos: true},
		{Name: "local", Type: "string", Desc: local}}
}

func port(s string) string {
	if strings.Contains(s, ":") {
		return s
	}
	return "tcp:" + s
}

func listResult(l []string, empty string) *Result {
	if len(l) == 0 {
		return &Result{Text: empty, Data: []string{}}
	}
	return &Result{Text: strings.Join(l, "\n"), Data: l}
}

func logs(c *Call) (*Result, error) {
	cmd := "logcat -v threadtime"
	if a := c.str("app"); a != "" {
		p, err := c.pkg(a)
		if err != nil {
			return nil, err
		}
		// The uid also matches logs of processes that already died, which is what one needs after a crash.
		uid, err := c.D.Sh(c, "cmd package list packages -U "+adb.Quote(p)+" | grep -F "+adb.Quote("package:"+p+" ")+" | grep -oE 'uid:[0-9]+' | cut -d: -f2")
		if err != nil || uid == "" {
			return nil, device.Errf("not_found", "没有安装 %s", p)
		}
		if sdk, _ := strconv.Atoi(c.D.SDK); sdk >= 31 {
			cmd += " --uid=" + uid
		} else {
			pid, _ := c.D.Sh(c, "pidof "+adb.Quote(p))
			if pid == "" {
				return nil, device.Errf("not_running", "%s 没有在运行", p)
			}
			cmd += " --pid=" + strings.Fields(pid)[0]
		}
	}
	var grep *regexp.Regexp
	var err error
	if g := c.str("grep"); g != "" {
		if grep, err = regexp.Compile(g); err != nil {
			return nil, bad("正则不对：%v", err)
		}
	}
	if w := c.str("wait_for"); w != "" {
		re, err := regexp.Compile(w)
		if err != nil {
			return nil, bad("正则不对：%v", err)
		}
		return waitLog(c, cmd+" -T 1 '*:"+c.str("level")+"'", re)
	}
	if s := c.str("since"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return nil, bad("since 写法例如 30s、5m、1h")
		}
		now, err := c.D.Sh(c, "date +%s")
		if err != nil {
			return nil, err
		}
		n, _ := strconv.ParseInt(now, 10, 64)
		cmd += fmt.Sprintf(" -T %d.000", n-int64(d.Seconds()))
	}
	s, err := c.D.Sh(c, cmd+" -d '*:"+c.str("level")+"'")
	if err != nil {
		return nil, err
	}
	var l []string
	for _, x := range strings.Split(s, "\n") {
		if x = strings.TrimRight(x, "\r"); x != "" && !strings.HasPrefix(x, "--------- ") && (grep == nil || grep.MatchString(x)) {
			l = append(l, x)
		}
	}
	if n := max(1, c.num("lines")); len(l) > n {
		l = l[len(l)-n:]
	}
	return listResult(l, "没有符合条件的日志"), nil
}

func waitLog(c *Call, cmd string, re *regexp.Regexp) (*Result, error) {
	t, err := c.D.Transport()
	if err != nil {
		return nil, err
	}
	limit := wait(c, 30)
	ctx, cancel := context.WithTimeout(c, limit)
	defer cancel()
	conn, err := adb.Open(ctx, t, "exec:"+cmd)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	start := time.Now()
	sc := bufio.NewScanner(conn)
	sc.Buffer(nil, 1<<20)
	first := true
	for sc.Scan() {
		x := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(x, "--------- ") {
			continue
		}
		if first { // -T 1 replays one old line
			first = false
			continue
		}
		if re.MatchString(x) {
			return &Result{Text: fmt.Sprintf("等到了，用时 %.1f 秒\n%s", time.Since(start).Seconds(), x), Data: x}, nil
		}
	}
	return nil, device.Errf("timeout", "等了 %.0f 秒也没有匹配的日志", time.Since(start).Seconds())
}

func crashes(c *Call) (*Result, error) {
	p := ""
	if a := c.str("app"); a != "" {
		var err error
		if p, err = c.pkg(a); err != nil {
			return nil, err
		}
	}
	s, err := c.D.Sh(c, "logcat -b crash -d -v threadtime -t 3000")
	if err != nil {
		return nil, err
	}
	head := regexp.MustCompile(`FATAL EXCEPTION|\*\*\* \*\*\* \*\*\*|beginning of crash`)
	prefix := regexp.MustCompile(`^(\d\d-\d\d \d\d:\d\d:\d\d\.\d+)\s+\d+\s+\d+ \w \S+\s*: ?`)
	var blocks []string
	for _, x := range strings.Split(s, "\n") {
		x = strings.TrimRight(x, "\r")
		if head.MatchString(x) {
			when := ""
			if m := prefix.FindStringSubmatch(x); m != nil {
				when = m[1]
			}
			if strings.HasPrefix(x, "---------") {
				continue
			}
			blocks = append(blocks, when+" "+prefix.ReplaceAllString(x, ""))
		} else if len(blocks) > 0 {
			blocks[len(blocks)-1] += "\n" + prefix.ReplaceAllString(x, "")
		}
	}
	// "Application Not Responding" reports live in the drop box.
	anr, err := c.D.Sh(c, "dumpsys dropbox --print data_app_anr 2>/dev/null | head -c 60000")
	if err == nil {
		for _, b := range strings.Split(anr, "========================================") {
			if strings.Contains(b, "data_app_anr") && strings.Contains(b, "Process:") {
				lines := strings.Split(strings.TrimSpace(b), "\n")
				blocks = append(blocks, "无响应 "+strings.Join(lines[:min(len(lines), 60)], "\n"))
			}
		}
	}
	kept := []string{}
	for _, b := range blocks {
		if p == "" || strings.Contains(b, p) {
			if r := []rune(b); len(r) > 6000 {
				b = string(r[:6000]) + "\n…"
			}
			kept = append(kept, strings.TrimSpace(b))
		}
	}
	if n := max(1, c.num("count")); len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	if len(kept) == 0 {
		return &Result{Text: "没有闪退或无响应记录", Data: kept}, nil
	}
	return &Result{Text: strings.Join(kept, "\n\n"), Data: kept}, nil
}

func push(c *Call) (*Result, error) {
	local, remote := c.str("local"), c.str("remote")
	if !filepath.IsAbs(local) {
		return nil, bad("local 需要绝对路径")
	}
	st, err := os.Stat(local)
	if err != nil {
		return nil, device.Errf("not_found", "找不到 %s", local)
	}
	t, err := c.D.Transport()
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(remote, "/") {
		if r, err := c.D.Shell(c, "[ -d "+adb.Quote(remote)+" ]"); err == nil && r.ExitCode == 0 {
			remote += "/"
		}
	}
	if strings.HasSuffix(remote, "/") {
		remote += filepath.Base(local)
	}
	send := func(from, to string, info os.FileInfo) error {
		f, err := os.Open(from)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := adb.Push(c, t, to, 0o644, info.ModTime(), f); err != nil {
			return device.Errf("push_failed", "传输 %s 失败：%v", filepath.Base(from), err)
		}
		return nil
	}
	files, bytes := 0, int64(0)
	if !st.IsDir() {
		if err := send(local, remote, st); err != nil {
			return nil, err
		}
		files, bytes = 1, st.Size()
	} else {
		err := filepath.WalkDir(local, func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(local, p)
			if err != nil {
				return err
			}
			files++
			bytes += info.Size()
			return send(p, remote+"/"+filepath.ToSlash(rel), info)
		})
		if err != nil {
			return nil, err
		}
	}
	if strings.HasPrefix(remote, "/sdcard/") || strings.HasPrefix(remote, "/storage/") {
		// Make photos and music show up in the phone's apps right away.
		c.D.Shell(c, "cmd activity broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d "+adb.Quote("file://"+remote))
	}
	return &Result{Text: fmt.Sprintf("已传到 %s（%d 个文件，%s）", remote, files, size(bytes)), Data: map[string]any{"remote": remote, "files": files, "bytes": bytes}}, nil
}

func webviews(c *Call) (*Result, error) {
	s, err := c.D.Sh(c, "cat /proc/net/unix | grep -oE '@(webview_devtools_remote_[0-9]+|chrome_devtools_remote|[a-z_]+_devtools_remote(_[0-9]+)?)$' | sort -u")
	if err != nil {
		if AsError(err).Code == "command_failed" {
			s = ""
		} else {
			return nil, err
		}
	}
	t, err := c.D.Transport()
	if err != nil {
		return nil, err
	}
	var l []string
	data := []map[string]any{}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, sock := range strings.Fields(s) {
		sock = strings.TrimPrefix(sock, "@")
		p, err := adb.Forward(c, t, "tcp:0", "localabstract:"+sock)
		if err != nil {
			return nil, err
		}
		base := "http://127.0.0.1:" + p
		resp, err := client.Get(base + "/json")
		if err != nil {
			adb.RemoveForward(c, t, "tcp:"+p)
			continue
		}
		var pages []map[string]any
		err = json.NewDecoder(resp.Body).Decode(&pages)
		resp.Body.Close()
		if err != nil || len(pages) == 0 {
			adb.RemoveForward(c, t, "tcp:"+p)
			continue
		}
		pid := sock[strings.LastIndex(sock, "_")+1:]
		owner := sock
		if _, err := strconv.Atoi(pid); err == nil {
			if n, err := c.D.Sh(c, "cat /proc/"+pid+"/cmdline | tr '\\0' ' '"); err == nil {
				owner = strings.TrimSpace(n)
			}
		}
		l = append(l, fmt.Sprintf("%s  %s/json", owner, base))
		for _, g := range pages {
			l = append(l, fmt.Sprintf("  %v  %v\n    %v", g["title"], g["url"], g["webSocketDebuggerUrl"]))
		}
		data = append(data, map[string]any{"app": owner, "socket": sock, "base": base, "pages": pages})
	}
	if len(data) == 0 {
		return &Result{Text: "没有可调试的网页。应用需要调用 WebView.setWebContentsDebuggingEnabled(true)", Data: data}, nil
	}
	return &Result{Text: strings.Join(l, "\n"), Data: data}, nil
}

func perf(c *Call) (*Result, error) {
	p := c.str("app")
	var err error
	if p == "" {
		f, err := c.foreground()
		if err != nil {
			return nil, err
		}
		p, _, _ = strings.Cut(f, "/")
	} else if p, err = c.pkg(p); err != nil {
		return nil, err
	}
	q := adb.Quote(p)
	s, err := c.D.Sh(c, "P=$(pidof "+q+" | cut -d' ' -f1); echo pid=$P; [ -n \"$P\" ] && { echo cpu=$(top -b -n 2 -d 1 -p $P -o %CPU 2>/dev/null | tail -1); "+
		"dumpsys meminfo $P | grep -E 'TOTAL PSS|Java Heap:|Native Heap:|Graphics:'; }; "+
		"dumpsys gfxinfo "+q+" | grep -E 'Total frames|Janky frames:|50th percentile|90th percentile|99th percentile'; "+
		"dumpsys battery | grep -E '^ *(level|temperature):'")
	if err != nil {
		return nil, err
	}
	num := func(re string) any {
		if m := regexp.MustCompile(re).FindStringSubmatch(s); m != nil {
			f, _ := strconv.ParseFloat(m[1], 64)
			return f
		}
		return nil
	}
	mb := func(re string) any {
		if f, ok := num(re).(float64); ok {
			return float64(int(f/102.4)) / 10
		}
		return nil
	}
	d := map[string]any{"package": p, "pid": num(`pid=(\d+)`), "cpu_percent": num(`cpu=\s*([\d.]+)`), "memory_mb": mb(`TOTAL PSS:\s*(\d+)`),
		"java_heap_mb": mb(`Java Heap:\s*(\d+)`), "native_heap_mb": mb(`Native Heap:\s*(\d+)`), "graphics_mb": mb(`Graphics:\s*(\d+)`),
		"frames": num(`Total frames rendered: (\d+)`), "janky_percent": num(`Janky frames: \d+ \(([\d.]+)%`), "frame_p50_ms": num(`50th percentile: (\d+)ms`),
		"frame_p90_ms": num(`90th percentile: (\d+)ms`), "frame_p99_ms": num(`99th percentile: (\d+)ms`), "battery": num(`level: (\d+)`)}
	if f, ok := num(`temperature: (\d+)`).(float64); ok {
		d["temperature_c"] = f / 10
	}
	if d["pid"] == nil {
		return nil, device.Errf("not_running", "%s 没有在运行", p)
	}
	show := func(k string) string {
		if d[k] == nil {
			return "未知"
		}
		return fmt.Sprint(d[k])
	}
	return &Result{Data: d, Text: fmt.Sprintf("%s\nCPU %s%%（单核为 100%%）\n内存 %s MB（Java %s，Native %s，图形 %s）\n帧数 %s，掉帧 %s%%，耗时 P50/P90/P99 = %s/%s/%s 毫秒\n电量 %s%%，温度 %s°C",
		p, show("cpu_percent"), show("memory_mb"), show("java_heap_mb"), show("native_heap_mb"), show("graphics_mb"), show("frames"), show("janky_percent"),
		show("frame_p50_ms"), show("frame_p90_ms"), show("frame_p99_ms"), show("battery"), show("temperature_c"))}, nil
}
