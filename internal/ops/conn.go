package ops

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"

	"xiaolingtong/internal/adb"
	"xiaolingtong/internal/device"
)

// DeviceInfo is how a phone is shown in lists.
type DeviceInfo struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Android   string   `json:"android"`
	Online    bool     `json:"online"`
	Links     []string `json:"links"`
	Trusted   bool     `json:"trusted"`
	Default   bool     `json:"default"`
	Blackout  bool     `json:"blackout"`
	Paused    bool     `json:"paused"`
	Handoff   string   `json:"handoff,omitempty"`
	Recording bool     `json:"recording"`
}

// Devices describes every known phone.
func (a *App) Devices(ctx context.Context) []DeviceInfo {
	out := []DeviceInfo{}
	for _, d := range a.Manager.List(ctx) {
		out = append(out, DeviceInfo{ID: d.ID, Name: d.Name, Android: d.Android, Online: d.Online(), Links: d.Links(), Trusted: a.Trusted(d.ID),
			Default: a.Config().Device == d.ID, Blackout: d.Blackout(), Paused: d.Paused(), Handoff: a.HandoffReason(d.ID), Recording: d.Recording() != nil})
	}
	return out
}

func init() {
	register(
		&Op{Name: "devices", Group: "连接", Core: true, NoDevice: true, Summary: "列出手机和它们的连接方式",
			Detail: "同一台手机的 USB 和 Wi-Fi 连接会合并成一台，自动优先用 USB，拔线后自动切到 Wi-Fi。",
			Run: func(c *Call) (*Result, error) {
				list := c.App.Devices(c)
				var l []string
				for _, d := range list {
					s := fmt.Sprintf("%s  %s  Android %s", d.ID, d.Name, d.Android)
					if !d.Online {
						s += "  已断开"
					} else {
						s += "  " + strings.Join(d.Links, "、")
					}
					for _, f := range []struct {
						on bool
						s  string
					}{{d.Default, "默认"}, {d.Trusted, "已放开危险操作"}, {d.Blackout, "熄屏操控中"}, {d.Paused, "用户接管中"}, {d.Recording, "录屏中"}} {
						if f.on {
							s += "  [" + f.s + "]"
						}
					}
					l = append(l, s)
				}
				p := c.App.Manager.Problems()
				for _, x := range p {
					l = append(l, "⚠ "+x)
				}
				if len(l) == 0 {
					l = append(l, "没有连接手机。请插上数据线并打开 USB 调试，或用 pair-qr / pair 走局域网")
				}
				return &Result{Text: strings.Join(l, "\n"), Data: map[string]any{"devices": list, "problems": p}}, nil
			}},
		&Op{Name: "wifi", Group: "连接", Summary: "把 USB 连着的手机切到局域网调试，之后可以拔线", Timeout: 90 * time.Second,
			Detail: "优先用不影响现有连接的方式开启；实在不行才重启手机的调试服务（会打断其它正在用 adb 的程序，所以需要确认）。",
			Run:    wifi},
		&Op{Name: "pair-qr", Group: "连接", NoDevice: true, Summary: "生成配对二维码，手机扫码后走局域网连接（Android 11 以上）",
			Detail: "手机上打开：开发者选项 → 无线调试 → 使用二维码配对设备。二维码 2 分钟内有效，手机和电脑要在同一个局域网。",
			Run:    pairQR},
		&Op{Name: "pair", Group: "连接", NoDevice: true, Summary: "用 6 位配对码配对（Android 11 以上）", Timeout: 60 * time.Second,
			Detail: "手机上打开：开发者选项 → 无线调试 → 使用配对码配对设备，会显示地址和配对码。",
			Params: []Param{
				{Name: "address", Type: "string", Desc: "配对窗口里的 IP:端口", Required: true, Pos: true},
				{Name: "code", Type: "string", Desc: "6 位配对码", Required: true, Pos: true}},
			Secret: "code", Examples: []string{"xlt pair 192.168.1.7:37123 123456"},
			Run: func(c *Call) (*Result, error) {
				s, err := adb.Host(c, "host:pair:"+c.str("code")+":"+c.str("address"))
				if err != nil {
					return nil, device.Errf("pair_failed", "配对失败：%v", err)
				}
				if !strings.Contains(s, "Successfully") {
					return nil, device.Errf("pair_failed", "配对失败：%s", s)
				}
				host, _, _ := net.SplitHostPort(c.str("address"))
				if d := waitLink(c, host, 8*time.Second); d != "" {
					return text("配对成功，已连接 %s", d), nil
				}
				return text("配对成功。如果没有自动连上，请用 connect 连接「无线调试」页面上显示的 IP:端口"), nil
			}},
		&Op{Name: "connect", Group: "连接", NoDevice: true, Summary: "连接局域网里的手机",
			Params:   []Param{{Name: "address", Type: "string", Desc: "IP 或 IP:端口，默认端口 5555", Required: true, Pos: true}},
			Examples: []string{"xlt connect 192.168.1.7"},
			Run: func(c *Call) (*Result, error) {
				a := c.str("address")
				if _, _, err := net.SplitHostPort(a); err != nil {
					a = net.JoinHostPort(a, "5555")
				}
				s, err := connect(c, a)
				return text("%s", s), err
			}},
		&Op{Name: "disconnect", Group: "连接", NoDevice: true, Danger: Risky, Summary: "断开一个局域网连接",
			Params: []Param{{Name: "address", Type: "string", Desc: "devices 里显示的地址", Required: true, Pos: true}},
			Run: func(c *Call) (*Result, error) {
				s, err := adb.Host(c, "host:disconnect:"+c.str("address"))
				return text("%s", s), err
			}},
		&Op{Name: "use", Group: "连接", Summary: "连着多台手机时，设定默认用哪台",
			Params: []Param{{Name: "name", Type: "string", Desc: "序列号或名称", Required: true, Pos: true}}, NoDevice: true,
			Run: func(c *Call) (*Result, error) {
				d, err := c.App.Manager.Get(c, c.str("name"), "")
				if err != nil {
					return nil, err
				}
				err = c.App.Update(func(cfg *Config) { cfg.Device = d.ID })
				c.App.Emit(Event{Type: "devices"})
				return text("默认手机已设为 %s（%s）", d.Name, d.ID), err
			}},
		&Op{Name: "trust", Group: "连接", Summary: "测试机专用：放开危险操作，卸载、清数据等不再要求确认，小米的 USB 安装弹窗也会自动允许",
			Detail: "重启手机仍然需要确认。只应在用户明确同意后开启。",
			Params: []Param{{Name: "state", Type: "string", Desc: "on 放开，off 恢复确认", Pos: true, Required: true, Enum: []string{"on", "off"}}},
			Run: func(c *Call) (*Result, error) {
				on := c.str("state") == "on"
				if on && c.Via != "window" && !c.confirmed {
					return nil, device.Errf("needs_confirm", "放开 %s 的危险操作前请先征得用户同意，再加 confirm=true 执行", c.D.Name)
				}
				err := c.App.Update(func(cfg *Config) {
					var l []string
					for _, t := range cfg.Trusted {
						if t != c.D.ID {
							l = append(l, t)
						}
					}
					if on {
						l = append(l, c.D.ID)
					}
					cfg.Trusted = l
				})
				c.App.Emit(Event{Type: "devices"})
				if on {
					return text("已放开 %s 的危险操作", c.D.Name), err
				}
				return text("已恢复 %s 的危险操作确认", c.D.Name), err
			}},
		&Op{Name: "history", Group: "连接", NoDevice: true, Summary: "查看最近的操作记录",
			Params: []Param{{Name: "count", Type: "int", Desc: "条数", Default: 30.0, Pos: true}},
			Run: func(c *Call) (*Result, error) {
				r := c.App.Recent()
				if n := max(1, c.num("count")); len(r) > n {
					r = r[len(r)-n:]
				}
				var l []string
				for _, a := range r {
					s := fmt.Sprintf("%s  %s  %s %s  %d 毫秒", a.Time.Format("15:04:05"), a.Via, a.Op, a.Args, a.MS)
					if !a.OK {
						s += "  失败：" + cut(a.Error, 100)
					}
					l = append(l, s)
				}
				res := listResult(l, "还没有操作记录")
				res.Data = r
				return res, nil
			}},
	)
}

func connect(ctx context.Context, addr string) (string, error) {
	s, err := adb.Host(ctx, "host:connect:"+addr)
	if err != nil {
		return "", device.Errf("connect_failed", "连接失败：%v", err)
	}
	if strings.Contains(s, "connected to") {
		return "已连接 " + addr, nil
	}
	return "", device.Errf("connect_failed", "连接 %s 失败：%s。确认手机和电脑在同一局域网，并已打开无线调试；Android 11 以上首次连接需要先配对（pair-qr 或 pair）", addr, s)
}

// waitLink waits until a phone is reachable through an address containing part.
func waitLink(c *Call, part string, limit time.Duration) string {
	for end := time.Now().Add(limit); time.Now().Before(end) && c.Err() == nil; time.Sleep(300 * time.Millisecond) {
		for _, d := range c.App.Manager.List(c) {
			for _, l := range d.Links() {
				if strings.Contains(l, part) {
					return d.Name
				}
			}
		}
		// TLS connections are named after the service, not the address: ask mDNS who lives there.
		if s, err := adb.Host(c, "host:mdns:services"); err == nil {
			for _, x := range strings.Split(s, "\n") {
				if f := strings.Fields(x); len(f) == 3 && strings.Contains(f[1], "_adb-tls-connect") && strings.HasPrefix(f[2], part+":") {
					adb.Host(c, "host:connect:"+f[2])
				}
			}
		}
	}
	return ""
}

func wifi(c *Call) (*Result, error) {
	for _, l := range c.D.Links() {
		if strings.HasPrefix(l, "wifi:") {
			return &Result{Text: "已经有局域网连接：" + strings.TrimPrefix(l, "wifi:") + "，可以直接拔掉数据线", Data: c.D.Links()}, nil
		}
	}
	ip, err := c.D.Sh(c, "ip -f inet addr show wlan0 | grep -oE 'inet [0-9.]+' | cut -d' ' -f2")
	if err != nil || ip == "" {
		return nil, device.Errf("no_wifi", "手机没有连上 Wi-Fi")
	}
	if p, _ := c.D.Sh(c, "getprop service.adb.tcp.port"); p != "" {
		if n, _ := strconv.Atoi(p); n > 0 {
			s, err := connect(c, ip+":"+p)
			return text("%s，可以拔掉数据线了", s), err
		}
	}
	if sdk, _ := strconv.Atoi(c.D.SDK); sdk >= 30 {
		if _, err := c.D.Sh(c, "settings put global adb_wifi_enabled 1"); err == nil {
			if waitLink(c, ip, 12*time.Second) != "" || hasWifi(c.D) {
				return text("无线调试已开启并连上，可以拔掉数据线了"), nil
			}
		}
	}
	if err := c.allow(Critical, "改用 5555 端口需要重启手机的调试服务，这"); err != nil {
		return nil, err
	}
	t, err := c.D.Transport()
	if err != nil {
		return nil, err
	}
	conn, err := adb.Open(c, t, "tcpip:5555")
	if err != nil {
		return nil, err
	}
	conn.Close()
	for i := 0; i < 10; i++ {
		time.Sleep(time.Second)
		if s, err := connect(c, ip+":5555"); err == nil {
			return text("%s，可以拔掉数据线了", s), nil
		}
	}
	return nil, device.Errf("connect_failed", "调试服务已切到 5555 端口，但连不上 %s", ip)
}

func hasWifi(d *device.Device) bool {
	for _, l := range d.Links() {
		if strings.HasPrefix(l, "wifi:") {
			return true
		}
	}
	return false
}

var reAddr = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+:\d+$`)

func pairQR(c *Call) (*Result, error) {
	rnd := func(n int) string {
		const set = "abcdefghjkmnpqrstuvwxyz23456789"
		b := make([]byte, n)
		for i := range b {
			k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
			b[i] = set[k.Int64()]
		}
		return string(b)
	}
	name, pass := "xlt-"+rnd(8), rnd(12)
	code, err := qr.Encode("WIFI:T:ADB;S:"+name+";P:"+pass+";;", qr.M)
	if err != nil {
		return nil, err
	}
	code.Scale = 10
	path, err := c.outPath("out", "pairing", ".png")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, code.PNG(), 0o600); err != nil {
		return nil, err
	}
	app := c.App
	// Pairing continues in the background: the phone announces itself once the code was scanned.
	go func() {
		defer os.Remove(path)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for ctx.Err() == nil {
			s, err := adb.Host(ctx, "host:mdns:services")
			if err == nil {
				for _, x := range strings.Split(s, "\n") {
					f := strings.Fields(x)
					if len(f) == 3 && f[0] == name && reAddr.MatchString(f[2]) {
						r, err := adb.Host(ctx, "host:pair:"+pass+":"+f[2])
						ok := err == nil && strings.Contains(r, "Successfully")
						msg := "配对成功，正在连接"
						if !ok {
							msg = fmt.Sprintf("配对失败：%s %v", r, err)
						}
						app.Emit(Event{Type: "pairing", Data: map[string]any{"ok": ok, "message": msg}})
						if ok {
							host, _, _ := net.SplitHostPort(f[2])
							waitLink(&Call{Context: ctx, App: app}, host, 15*time.Second)
						}
						return
					}
				}
			}
			time.Sleep(700 * time.Millisecond)
		}
		app.Emit(Event{Type: "pairing", Data: map[string]any{"ok": false, "message": "二维码已过期"}})
	}()
	return &Result{Text: "请用户扫描二维码：" + path + "\n手机上打开 开发者选项 → 无线调试 → 使用二维码配对设备。2 分钟内有效，用 devices 查看是否连上",
		Data: map[string]any{"path": path, "base64": base64.StdEncoding.EncodeToString(code.PNG())}, Image: code.PNG(), Mime: "image/png"}, nil
}
