package ops

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"xiaolingtong/internal/adb"
	"xiaolingtong/internal/device"
)

type appInfo struct {
	Package    string `json:"package"`
	Label      string `json:"label"`
	Version    string `json:"version"`
	System     bool   `json:"system"`
	Launchable bool   `json:"launchable"`
	Debuggable bool   `json:"debuggable"`
}

var rePkg = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

func (c *Call) apps(system bool) ([]appInfo, error) {
	var r struct{ Apps []appInfo }
	_, err := c.D.Call(c, "apps", map[string]any{"system": system}, &r)
	sort.Slice(r.Apps, func(i, j int) bool { return r.Apps[i].Package < r.Apps[j].Package })
	return r.Apps, err
}

// pkg accepts a package name or an app's visible name.
func (c *Call) pkg(name string) (string, error) {
	if rePkg.MatchString(name) || name == "android" {
		return name, nil
	}
	list, err := c.apps(false)
	if err != nil {
		return "", err
	}
	var exact, partial []appInfo
	for _, a := range list {
		if strings.EqualFold(a.Label, name) {
			exact = append(exact, a)
		} else if strings.Contains(strings.ToLower(a.Label), strings.ToLower(name)) {
			partial = append(partial, a)
		}
	}
	if len(exact) == 0 {
		exact = partial
	}
	switch len(exact) {
	case 0:
		return "", device.Errf("not_found", "手机上没有名为 %q 的应用，用 apps 查看列表", name)
	case 1:
		return exact[0].Package, nil
	}
	var l []string
	for _, a := range exact {
		l = append(l, a.Label+" "+a.Package)
	}
	return "", device.Errf("ambiguous", "%q 匹配到多个应用，请用包名：\n%s", name, strings.Join(l, "\n"))
}

func (c *Call) foreground() (string, error) {
	s, err := c.D.Sh(c, "dumpsys activity activities | grep -E 'topResumedActivity|mResumedActivity' | head -1")
	if err != nil {
		return "", err
	}
	if m := regexp.MustCompile(`u\d+ ([\w.]+/[\w.$]+)`).FindStringSubmatch(s); m != nil {
		return m[1], nil
	}
	return "", nil
}

// launch starts an app and returns the system's report.
func (c *Call) launch(pkg, activity string) (string, error) {
	comp := activity
	if comp == "" {
		s, err := c.D.Sh(c, "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER "+adb.Quote(pkg))
		if err != nil {
			return "", err
		}
		lines := strings.Fields(s)
		if len(lines) > 0 {
			comp = lines[len(lines)-1]
		}
		if !strings.Contains(comp, "/") {
			return "", device.Errf("not_found", "%s 没有安装，或没有可以打开的界面", pkg)
		}
	} else if !strings.Contains(comp, "/") {
		comp = pkg + "/" + comp
	}
	out, err := c.D.Sh(c, "cmd activity start-activity -W -n "+adb.Quote(comp))
	if err != nil {
		return "", err
	}
	if strings.Contains(out, "Error") || strings.Contains(out, "Exception") {
		return "", device.Errf("launch_failed", "打开 %s 失败：%s", comp, out)
	}
	s := "已打开 " + comp
	if m := regexp.MustCompile(`TotalTime: (\d+)`).FindStringSubmatch(out); m != nil {
		s += "，启动用时 " + m[1] + " 毫秒"
	}
	return s, nil
}

func init() {
	pApp := Param{Name: "app", Type: "string", Desc: "包名，或应用在桌面上的名字", Required: true, Pos: true}
	register(
		&Op{Name: "apps", Group: "应用", Core: true, Summary: "列出手机上的应用",
			Params: []Param{
				{Name: "find", Type: "string", Desc: "按名字或包名过滤", Pos: true},
				{Name: "system", Type: "bool", Desc: "包含没有图标的系统应用"}},
			Run: func(c *Call) (*Result, error) {
				list, err := c.apps(c.on("system"))
				if err != nil {
					return nil, err
				}
				f := strings.ToLower(c.str("find"))
				var l []string
				kept := []appInfo{}
				for _, a := range list {
					if f != "" && !strings.Contains(strings.ToLower(a.Package+" "+a.Label), f) {
						continue
					}
					kept = append(kept, a)
					s := a.Package + "  " + a.Label + "  " + a.Version
					if a.System {
						s += "  系统"
					}
					if a.Debuggable {
						s += "  可调试"
					}
					l = append(l, s)
				}
				return &Result{Text: fmt.Sprintf("共 %d 个\n%s", len(kept), strings.Join(l, "\n")), Data: kept}, nil
			}},
		&Op{Name: "app", Group: "应用", Summary: "查看一个应用的版本、路径、权限和运行状态",
			Params: []Param{pApp},
			Run: func(c *Call) (*Result, error) {
				p, err := c.pkg(c.str("app"))
				if err != nil {
					return nil, err
				}
				s, err := c.D.Sh(c, "dumpsys package "+adb.Quote(p)+"; echo; echo xlt-pid=$(pidof "+adb.Quote(p)+")")
				if err != nil {
					return nil, err
				}
				get := func(re string) string {
					if m := regexp.MustCompile(re).FindStringSubmatch(s); m != nil {
						return strings.TrimSpace(m[1])
					}
					return ""
				}
				if get(`versionName=(\S+)`) == "" && get(`codePath=(\S+)`) == "" {
					return nil, device.Errf("not_found", "没有安装 %s", p)
				}
				granted, denied := []string{}, []string{}
				for _, m := range regexp.MustCompile(`(?m)^\s+([\w.]+): granted=(true|false), flags`).FindAllStringSubmatch(s, -1) {
					name := strings.TrimPrefix(m[1], "android.permission.")
					if m[2] == "true" {
						granted = append(granted, name)
					} else {
						denied = append(denied, name)
					}
				}
				d := map[string]any{"package": p, "version": get(`versionName=(\S+)`), "version_code": get(`versionCode=(\d+)`),
					"min_sdk": get(`minSdk=(\d+)`), "target_sdk": get(`targetSdk=(\d+)`), "installed": get(`firstInstallTime=(.+)`),
					"updated": get(`lastUpdateTime=(.+)`), "path": get(`codePath=(\S+)`), "data_dir": get(`dataDir=(\S+)`),
					"debuggable": strings.Contains(get(`pkgFlags=\[(.*)\]`), "DEBUGGABLE"), "pid": get(`xlt-pid=(.*)`),
					"granted": granted, "denied": denied}
				pid := d["pid"].(string)
				if pid == "" {
					pid = "未运行"
				}
				t := fmt.Sprintf("%s  版本 %s（%s）  SDK %s→%s\n安装 %s  更新 %s\n程序 %s\n数据 %s\n可调试 %t  进程 %s\n已授权：%s\n未授权：%s", p, d["version"],
					d["version_code"], d["min_sdk"], d["target_sdk"], d["installed"], d["updated"], d["path"], d["data_dir"], d["debuggable"], pid,
					strings.Join(granted, "、"), strings.Join(denied, "、"))
				return &Result{Text: t, Data: d}, nil
			}},
		&Op{Name: "current", Group: "应用", Summary: "查看前台应用和页面",
			Run: func(c *Call) (*Result, error) {
				f, err := c.foreground()
				if err != nil {
					return nil, err
				}
				if f == "" {
					return &Result{Text: "没有前台应用（可能在锁屏）", Data: map[string]any{}}, nil
				}
				p, a, _ := strings.Cut(f, "/")
				return &Result{Text: f, Data: map[string]any{"package": p, "activity": a}}, nil
			}},
		&Op{Name: "launch", Group: "应用", Core: true, Acts: true, Summary: "打开应用",
			Params: []Param{pApp,
				{Name: "activity", Type: "string", Desc: "指定页面，例如 .MainActivity"},
				{Name: "restart", Type: "bool", Desc: "先强制停止，从头启动"}, pQuick},
			Examples: []string{"xlt launch 设置", "xlt launch com.example.app --restart"},
			Run: func(c *Call) (*Result, error) {
				p, err := c.pkg(c.str("app"))
				if err != nil {
					return nil, err
				}
				if c.on("restart") {
					if _, err := c.D.Sh(c, "am force-stop "+adb.Quote(p)); err != nil {
						return nil, err
					}
				}
				s, err := c.launch(p, c.str("activity"))
				if err != nil || c.on("quick") {
					return &Result{Text: s}, err
				}
				t, err := c.dump(false, 400, 4000)
				if err != nil {
					return nil, err
				}
				return &Result{Text: s + "\n" + render(t, 40), Data: t}, nil
			}},
		&Op{Name: "stop", Group: "应用", Acts: true, Summary: "强制停止应用", Params: []Param{pApp},
			Run: func(c *Call) (*Result, error) {
				p, err := c.pkg(c.str("app"))
				if err != nil {
					return nil, err
				}
				_, err = c.D.Sh(c, "am force-stop "+adb.Quote(p))
				return text("已停止 %s", p), err
			}},
		&Op{Name: "install", Group: "应用", Core: true, Summary: "从电脑安装 APK（USB 和局域网都可以）", Timeout: 10 * time.Minute,
			Detail: "已安装时覆盖并保留数据。支持多个拆分 APK 和 .xapk。小米手机需要在开发者选项打开「USB 安装」，首次可能要在手机上点允许。",
			Params: []Param{
				{Name: "files", Type: "list", Desc: "APK 的绝对路径", Required: true, Pos: true, Rest: true},
				{Name: "launch", Type: "bool", Desc: "装完直接打开"},
				{Name: "grant", Type: "bool", Desc: "自动授予全部运行时权限"},
				{Name: "downgrade", Type: "bool", Desc: "允许装更旧的版本"}},
			Examples: []string{"xlt install D:/app/app-debug.apk --launch"},
			Run:      install},
		&Op{Name: "uninstall", Group: "应用", Danger: Risky, Acts: true, Summary: "卸载应用",
			Params: []Param{pApp, {Name: "keep_data", Type: "bool", Desc: "保留应用数据"}},
			Run: func(c *Call) (*Result, error) {
				p, err := c.pkg(c.str("app"))
				if err != nil {
					return nil, err
				}
				k := ""
				if c.on("keep_data") {
					k = "-k "
				}
				out, err := c.D.Sh(c, "cmd package uninstall "+k+adb.Quote(p))
				if err != nil {
					return nil, err
				}
				if !strings.Contains(out, "Success") {
					return nil, device.Errf("uninstall_failed", "卸载失败：%s", out)
				}
				return text("已卸载 %s", p), nil
			}},
		&Op{Name: "clear", Group: "应用", Danger: Risky, Acts: true, Summary: "清除应用的全部数据，回到刚安装的状态", Params: []Param{pApp},
			Run: func(c *Call) (*Result, error) {
				p, err := c.pkg(c.str("app"))
				if err != nil {
					return nil, err
				}
				out, err := c.D.Sh(c, "pm clear "+adb.Quote(p))
				if err != nil {
					return nil, err
				}
				if !strings.Contains(out, "Success") {
					return nil, device.Errf("clear_failed", "清除失败：%s", out)
				}
				return text("已清除 %s 的数据", p), nil
			}},
		&Op{Name: "permission", Group: "应用", Summary: "授予或收回应用权限",
			Params: []Param{
				{Name: "action", Type: "string", Desc: "grant 授予，revoke 收回", Required: true, Pos: true, Enum: []string{"grant", "revoke"}},
				pApp,
				{Name: "name", Type: "string", Desc: "权限名，例如 CAMERA", Required: true, Pos: true}},
			Examples: []string{"xlt permission grant com.example.app CAMERA"},
			Run: func(c *Call) (*Result, error) {
				p, err := c.pkg(c.str("app"))
				if err != nil {
					return nil, err
				}
				n := c.str("name")
				if !strings.Contains(n, ".") {
					n = "android.permission." + n
				}
				_, err = c.D.Sh(c, "pm "+c.str("action")+" "+adb.Quote(p)+" "+adb.Quote(n))
				return text("已%s %s", map[string]string{"grant": "授予", "revoke": "收回"}[c.str("action")], n), err
			}},
		&Op{Name: "open", Group: "应用", Core: true, Acts: true, Summary: "打开网址或应用内链接（deep link）",
			Params: []Param{
				{Name: "url", Type: "string", Desc: "网址或 scheme 链接", Required: true, Pos: true},
				{Name: "app", Type: "string", Desc: "指定用哪个应用打开"}, pQuick},
			Examples: []string{"xlt open https://example.com", "xlt open myapp://order/1"},
			Run: func(c *Call) (*Result, error) {
				cmd := "cmd activity start-activity -W -a android.intent.action.VIEW -d " + adb.Quote(c.str("url"))
				if a := c.str("app"); a != "" {
					p, err := c.pkg(a)
					if err != nil {
						return nil, err
					}
					cmd += " " + adb.Quote(p)
				}
				return c.act("已打开 "+c.str("url"), nil, func() error {
					out, err := c.D.Sh(c, cmd)
					if err == nil && strings.Contains(out, "Error") {
						return device.Errf("launch_failed", "没有应用能打开这个链接：%s", out)
					}
					return err
				})
			}},
	)
}

type apk struct {
	name string
	size int64
	open func() (io.ReadCloser, error)
}

func install(c *Call) (*Result, error) {
	var apks []apk
	for _, f := range c.list("files") {
		path := fmt.Sprint(f)
		if !filepath.IsAbs(path) {
			return nil, bad("需要绝对路径，收到 %q", path)
		}
		st, err := os.Stat(path)
		if err != nil {
			return nil, device.Errf("not_found", "找不到文件 %s", path)
		}
		switch ext := strings.ToLower(filepath.Ext(path)); ext {
		case ".apk":
			apks = append(apks, apk{filepath.Base(path), st.Size(), func() (io.ReadCloser, error) { return os.Open(path) }})
		case ".xapk", ".apkm", ".apks":
			z, err := zip.OpenReader(path)
			if err != nil {
				return nil, err
			}
			defer z.Close()
			for _, e := range z.File {
				if e.Name == "toc.pb" {
					return nil, bad("这是 bundletool 生成的 .apks，请先用 bundletool install-apks 或导出 universal APK")
				}
				if strings.HasSuffix(strings.ToLower(e.Name), ".apk") {
					apks = append(apks, apk{filepath.Base(e.Name), int64(e.UncompressedSize64), e.Open})
				}
			}
		default:
			return nil, bad("不支持的安装包 %s", filepath.Base(path))
		}
	}
	if len(apks) == 0 {
		return nil, bad("安装包里没有 APK")
	}
	pkg := ""
	for _, a := range apks {
		if pkg = packageName(a); pkg != "" {
			break
		}
	}
	t, err := c.D.Transport()
	if err != nil {
		return nil, err
	}
	flags := "-r -t"
	if c.on("grant") {
		flags += " -g"
	}
	if c.on("downgrade") {
		flags += " -d"
	}
	start := time.Now()
	if c.App.Trusted(c.D.ID) {
		done := make(chan struct{})
		defer close(done)
		go c.acceptInstall(done)
	}
	feed := func(cmd string, a apk) (string, error) {
		r, err := a.open()
		if err != nil {
			return "", err
		}
		defer r.Close()
		return adb.Feed(c, t, cmd, r)
	}
	var out string
	var total int64
	if len(apks) == 1 {
		total = apks[0].size
		out, err = feed(fmt.Sprintf("cmd package install %s -S %d 2>&1", flags, total), apks[0])
	} else {
		for _, a := range apks {
			total += a.size
		}
		if out, err = c.D.Sh(c, fmt.Sprintf("cmd package install-create %s -S %d", flags, total)); err != nil {
			return nil, err
		}
		m := regexp.MustCompile(`\[(\d+)\]`).FindStringSubmatch(out)
		if m == nil {
			return nil, device.Errf("install_failed", "安装失败：%s", out)
		}
		for i, a := range apks {
			out, err = feed(fmt.Sprintf("cmd package install-write -S %d %s %d.apk - 2>&1", a.size, m[1], i), a)
			if err != nil || !strings.Contains(out, "Success") {
				c.D.Shell(c, "cmd package install-abandon "+m[1])
				return nil, device.Errf("install_failed", "写入 %s 失败：%s %v", a.name, strings.TrimSpace(out), err)
			}
		}
		out, err = c.D.Sh(c, "cmd package install-commit "+m[1])
	}
	if err != nil {
		return nil, err
	}
	if !strings.Contains(out, "Success") {
		return nil, device.Errf("install_failed", "安装失败：%s%s", strings.TrimSpace(out), installHint(out))
	}
	s := fmt.Sprintf("安装成功：%s，%s，用时 %.1f 秒", pkg, size(total), time.Since(start).Seconds())
	if c.on("launch") {
		if pkg == "" {
			return &Result{Text: s + "\n没能从安装包读出包名，请用 launch 手动打开"}, nil
		}
		l, err := c.launch(pkg, "")
		if err != nil {
			return nil, err
		}
		s += "\n" + l
	}
	return &Result{Text: s, Data: map[string]any{"package": pkg, "bytes": total, "seconds": time.Since(start).Seconds()}}, nil
}

// acceptInstall presses "continue" in Xiaomi's USB install prompt, which cancels the installation when nobody
// answers within a few seconds. Only used on phones the user opened up with trust.
func (c *Call) acceptInstall(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case <-time.After(700 * time.Millisecond):
		}
		f, err := c.foreground()
		if err != nil || !strings.HasSuffix(f, ".install.AdbInstallActivity") {
			continue
		}
		t, err := c.dump(false, 0, 0)
		if err != nil {
			continue
		}
		for _, n := range match(t, "继续安装") {
			if t.Windows[n.Window].Pkg == "com.miui.securitycenter" {
				x, y := n.Center()
				c.gesture(taps(x, y, 1, 0))
			}
		}
	}
}

func installHint(out string) string {
	for k, v := range map[string]string{
		"USER_RESTRICTED":      "手机拒绝了安装。请在开发者选项打开「USB 安装」，并在手机弹窗里点「继续安装」（几秒内不点会自动取消）。测试机可以用 trust on 放开，之后会自动允许",
		"UPDATE_INCOMPATIBLE":  "签名和已安装的版本不同，需要先卸载旧版（会丢失数据）",
		"VERSION_DOWNGRADE":    "手机上的版本更新，需要加 --downgrade，或先卸载",
		"OLDER_SDK":            "这个 APK 要求更高的 Android 版本",
		"NO_MATCHING_ABIS":     "APK 不包含这台手机 CPU 架构的库",
		"INSUFFICIENT_STORAGE": "手机存储空间不足",
		"TEST_ONLY":            "这是仅供测试的 APK",
	} {
		if strings.Contains(out, k) {
			return "\n" + v
		}
	}
	return ""
}

// packageName reads the package from an APK's binary manifest. It returns "" when that is not possible.
func packageName(a apk) string {
	r, err := a.open()
	if err != nil {
		return ""
	}
	defer r.Close()
	var ra io.ReaderAt
	if f, ok := r.(*os.File); ok {
		ra = f
	} else {
		b, err := io.ReadAll(r)
		if err != nil {
			return ""
		}
		ra = bytes.NewReader(b)
	}
	z, err := zip.NewReader(ra, a.size)
	if err != nil {
		return ""
	}
	f, err := z.Open("AndroidManifest.xml")
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16<<20))
	if err != nil {
		return ""
	}
	return manifestPackage(b)
}

func manifestPackage(b []byte) (pkg string) {
	defer func() {
		if recover() != nil { // a malformed file only costs us the name
			pkg = ""
		}
	}()
	u16 := func(o int) int { return int(binary.LittleEndian.Uint16(b[o:])) }
	u32 := func(o int) int { return int(binary.LittleEndian.Uint32(b[o:])) }
	pool := 8 // the string pool follows the file header
	count, flags, data := u32(pool+8), u32(pool+16), pool+u32(pool+20)
	str := func(i int) string {
		if i < 0 || i >= count {
			return ""
		}
		o := data + u32(pool+28+4*i)
		if flags&0x100 != 0 { // UTF-8, preceded by its length in characters and in bytes
			skip := func() int {
				n := int(b[o])
				o++
				if n&0x80 != 0 {
					n = (n&0x7f)<<8 | int(b[o])
					o++
				}
				return n
			}
			skip()
			n := skip()
			return string(b[o : o+n])
		}
		n := u16(o)
		o += 2
		if n&0x8000 != 0 {
			n = (n&0x7fff)<<16 | u16(o)
			o += 2
		}
		w := make([]uint16, n)
		for k := range w {
			w[k] = uint16(u16(o + 2*k))
		}
		return string(utf16.Decode(w))
	}
	for o := pool + u32(pool+4); o+8 <= len(b); o += u32(o + 4) {
		if u16(o) != 0x0102 { // start of an element
			continue
		}
		attr := o + 16 + u16(o+24)
		for i := 0; i < u16(o+28); i++ {
			if at := attr + i*20; str(u32(at+4)) == "package" {
				return str(u32(at + 8))
			}
		}
		return ""
	}
	return ""
}
