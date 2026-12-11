package ops

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"xiaolingtong/internal/device"
)

// outPath returns where to save a file: the caller's choice, or a fresh name in the data folder.
func (c *Call) outPath(param, folder, ext string) (string, error) {
	p := c.str(param)
	if p == "" {
		p = filepath.Join(c.App.Dir, folder, time.Now().Format("20060102-150405.000")+ext)
	} else if !filepath.IsAbs(p) {
		return "", bad("%s 需要绝对路径，收到 %q", param, p)
	}
	return p, os.MkdirAll(filepath.Dir(p), 0o755)
}

// keepNewest deletes the oldest files of a folder so that automatic screenshots do not pile up.
func keepNewest(dir string, n int) {
	list, err := os.ReadDir(dir) // sorted by name, which starts with the time
	if err != nil {
		return
	}
	for _, e := range list[:max(0, len(list)-n)] {
		os.Remove(filepath.Join(dir, e.Name()))
	}
}

// mayLock guards actions that put the phone to sleep: if it has a password, only the user can open it again.
func (c *Call) mayLock() error {
	if c.confirmed || c.Via == "window" {
		return nil
	}
	st, err := c.D.State(c)
	if err != nil || !st.HasPassword || st.Locked {
		return err
	}
	return device.Errf("needs_confirm", "手机设有锁屏密码，休眠后只有用户能解锁，界面操作会中断。只想黑屏请用 blackout on；确实要休眠请先征得用户同意，再加 confirm=true")
}

func init() {
	register(
		&Op{Name: "screenshot", Group: "看", Core: true, Summary: "截图（默认缩小压缩，适合 agent 查看）",
			Detail: "返回图片路径和换算比例。能用 ui 读到控件时优先用 ui；游戏、视频、自绘画面用截图加坐标。",
			Params: []Param{
				{Name: "out", Type: "string", Desc: "保存到这个绝对路径；不填则存到小灵通数据目录（只留最近 200 张）", Pos: true},
				{Name: "max", Type: "int", Desc: "长边最大像素，0 为原始大小", Default: 1024.0},
				{Name: "target", Type: "string", Desc: "只截这个元素，写法同 tap 的目标"},
				{Name: "crop", Type: "string", Desc: "只截这个区域：左,上,右,下（屏幕像素）"},
				{Name: "format", Type: "string", Desc: "图片格式", Enum: []string{"jpg", "png"}, Default: "jpg"},
				{Name: "quality", Type: "int", Desc: "JPEG 质量 1–100", Default: 80.0},
				{Name: "base64", Type: "bool", Desc: "在 data 里附带 base64 图片（HTTP 调用用）"}},
			Examples: []string{"xlt screenshot", "xlt screenshot D:/shots/a.png --max 0 --format png", "xlt screenshot --target '#captcha'"},
			Run: func(c *Call) (*Result, error) {
				args := map[string]any{"max": c.num("max"), "format": c.str("format"), "quality": c.num("quality")}
				if t := c.str("target"); t != "" {
					p, _, err := c.resolve(t, 0, wait(c, 3))
					if err != nil {
						return nil, err
					}
					if p.node == nil {
						return nil, bad("target 需要一个元素，截区域请用 crop")
					}
					args["crop"] = p.node.Bounds
				} else if s := c.str("crop"); s != "" {
					var r [4]int
					if n, _ := fmt.Sscanf(strings.ReplaceAll(s, " ", ""), "%d,%d,%d,%d", &r[0], &r[1], &r[2], &r[3]); n != 4 || r[2] <= r[0] || r[3] <= r[1] {
						return nil, bad("crop 写法是 左,上,右,下，例如 0,200,1080,900")
					}
					args["crop"] = r
				}
				auto := c.str("out") == ""
				path, err := c.outPath("out", "shots", "."+c.str("format"))
				if err != nil {
					return nil, err
				}
				var m struct {
					Width   int     `json:"width"`
					Height  int     `json:"height"`
					ScreenW int     `json:"screen_width"`
					ScreenH int     `json:"screen_height"`
					OffX    int     `json:"offset_x"`
					OffY    int     `json:"offset_y"`
					Scale   float64 `json:"scale"`
					Secure  bool    `json:"secure"`
				}
				img, err := c.D.Call(c, "shot", args, &m)
				if err != nil {
					return nil, err
				}
				if err := os.WriteFile(path, img, 0o644); err != nil {
					return nil, err
				}
				if auto {
					keepNewest(filepath.Dir(path), 200)
				}
				s := fmt.Sprintf("%s\n图片 %dx%d，屏幕 %dx%d", path, m.Width, m.Height, m.ScreenW, m.ScreenH)
				if m.Scale != 1 || m.OffX != 0 || m.OffY != 0 {
					s += fmt.Sprintf("；屏幕坐标 = 图上坐标 × %.3f", m.Scale)
					if m.OffX != 0 || m.OffY != 0 {
						s += fmt.Sprintf(" + (%d,%d)", m.OffX, m.OffY)
					}
				}
				if m.Secure {
					s += "\n注意：画面里有受系统保护的内容，那部分会是黑的"
				}
				data := map[string]any{"path": path, "width": m.Width, "height": m.Height, "screen_width": m.ScreenW, "screen_height": m.ScreenH,
					"scale": m.Scale, "offset_x": m.OffX, "offset_y": m.OffY, "secure": m.Secure}
				if c.on("base64") {
					data["base64"] = base64.StdEncoding.EncodeToString(img)
				}
				mime := "image/jpeg"
				if c.str("format") == "png" {
					mime = "image/png"
				}
				return &Result{Text: s, Data: data, Image: img, Mime: mime}, nil
			}},
		&Op{Name: "blackout", Group: "屏幕", Core: true, Summary: "熄屏操控开关：手机黑屏并锁住触摸防误碰，手机照常工作，电脑端照常看画面和操作",
			Detail: "屏幕断电但系统不休眠，应用继续运行。在手机上按一下电源键就会恢复亮屏和触摸；小灵通退出或断开时也会自动恢复。",
			Params: []Param{
				{Name: "state", Type: "string", Desc: "on 熄屏，off 恢复，status 查询", Pos: true, Enum: []string{"on", "off", "status"}, Default: "status"},
				{Name: "keep_touch", Type: "bool", Desc: "熄屏但不锁触摸"}},
			Examples: []string{"xlt blackout on", "xlt blackout off"},
			Run: func(c *Call) (*Result, error) {
				switch c.str("state") {
				case "on":
					locked, err := c.D.SetBlackout(c, true, !c.on("keep_touch"))
					if err != nil {
						return nil, err
					}
					s := "手机已熄屏，仍在正常工作。在手机上按电源键即可恢复"
					if !locked && !c.on("keep_touch") {
						s += "\n注意：这台手机不允许锁定触摸屏，熄屏后误碰可能仍然有效"
					}
					return &Result{Text: s, Data: map[string]any{"on": true, "touch_locked": locked}}, nil
				case "off":
					if _, err := c.D.SetBlackout(c, false, false); err != nil {
						return nil, err
					}
					return &Result{Text: "手机屏幕已恢复", Data: map[string]any{"on": false, "touch_locked": false}}, nil
				}
				st, err := c.D.State(c)
				if err != nil {
					return nil, err
				}
				s := "手机屏幕正常显示"
				if st.ScreenOffMode {
					s = "熄屏操控中，触摸已锁定"
					if !st.TouchLocked {
						s = "熄屏操控中，触摸未锁定"
					}
				}
				return &Result{Text: s, Data: map[string]any{"on": st.ScreenOffMode, "touch_locked": st.TouchLocked}}, nil
			}},
		&Op{Name: "wake", Group: "屏幕", Acts: true, Summary: "唤醒手机，并划开没有密码的锁屏",
			Run: func(c *Call) (*Result, error) {
				if _, err := c.D.Call(c, "wake", nil, nil); err != nil {
					return nil, err
				}
				if _, err := c.D.Sh(c, "wm dismiss-keyguard"); err != nil {
					return nil, err
				}
				time.Sleep(500 * time.Millisecond)
				st, err := c.D.State(c)
				if err != nil {
					return nil, err
				}
				if st.Locked {
					return &Result{Text: "已唤醒，但手机有锁屏密码，需要用户解锁。可以用 handoff 请用户来操作", Data: st}, nil
				}
				return &Result{Text: "手机已唤醒并解锁", Data: st}, nil
			}},
		&Op{Name: "sleep", Group: "屏幕", Acts: true, Summary: "让手机真正休眠并锁屏。只想黑屏但继续工作请用 blackout",
			Run: func(c *Call) (*Result, error) {
				if err := c.mayLock(); err != nil {
					return nil, err
				}
				if c.D.Blackout() {
					if _, err := c.D.SetBlackout(c, false, false); err != nil {
						return nil, err
					}
				}
				_, err := c.D.Call(c, "key", map[string]any{"code": 223}, nil)
				return text("手机已休眠"), err
			}},
		&Op{Name: "rotate", Group: "屏幕", Acts: true, Summary: "设置屏幕方向",
			Params: []Param{{Name: "to", Type: "string", Desc: "方向", Pos: true, Required: true, Enum: []string{"auto", "portrait", "landscape", "0", "90", "180", "270"}}},
			Run: func(c *Call) (*Result, error) {
				n, fixed := map[string]string{"portrait": "0", "0": "0", "landscape": "1", "90": "1", "180": "2", "270": "3"}[c.str("to")]
				now, old := "free", "settings put system accelerometer_rotation 1"
				if fixed {
					now, old = "lock "+n, "settings put system accelerometer_rotation 0 && settings put system user_rotation "+n
				}
				// wm changes mode and direction in one step; phones before Android 12 only have the settings.
				cmd := "if wm 2>&1 | grep -q '^  user-rotation'; then wm user-rotation " + now + "; else " + old + "; fi"
				if _, err := c.D.Sh(c, cmd); err != nil {
					return nil, err
				}
				var st device.State
				var err error
				for i := 0; i < 20; i++ { // slow phones take seconds to turn
					time.Sleep(250 * time.Millisecond)
					if st, err = c.D.State(c); err != nil {
						return nil, err
					}
					if i >= 2 && (!fixed || strconv.Itoa(st.Rotation) == n) {
						break
					}
					if i%5 == 4 { // an app that is just opening makes the system undo the change
						if _, err := c.D.Sh(c, cmd); err != nil {
							return nil, err
						}
					}
				}
				return &Result{Text: fmt.Sprintf("方向已设为 %s，当前屏幕 %dx%d（部分应用会固定自己的方向）", c.str("to"), st.Width, st.Height), Data: st}, nil
			}},
		&Op{Name: "panel", Group: "屏幕", Acts: true, Summary: "展开通知栏、快捷设置，或全部收起",
			Params: []Param{{Name: "which", Type: "string", Desc: "哪个面板", Pos: true, Required: true, Enum: []string{"notifications", "settings", "close"}}, pQuick},
			Run: func(c *Call) (*Result, error) {
				cmd := map[string]string{"notifications": "expand-notifications", "settings": "expand-settings", "close": "collapse"}[c.str("which")]
				return c.act("已执行", nil, func() error { _, err := c.D.Sh(c, "cmd statusbar "+cmd); return err })
			}},
		&Op{Name: "record", Group: "屏幕", Summary: "录屏为 MP4，不限时长",
			Params: []Param{
				{Name: "action", Type: "string", Desc: "start 开始，stop 结束，status 查询", Pos: true, Required: true, Enum: []string{"start", "stop", "status"}},
				{Name: "out", Type: "string", Desc: "保存到这个绝对路径（开始时指定）", Pos: true}},
			Examples: []string{"xlt record start", "xlt record stop"},
			Run: func(c *Call) (*Result, error) {
				switch c.str("action") {
				case "start":
					path, err := c.outPath("out", "records", ".mp4")
					if err != nil {
						return nil, err
					}
					if _, err := c.D.StartRecording(c, path); err != nil {
						return nil, err
					}
					c.App.Emit(Event{Type: "devices"})
					return &Result{Text: "开始录屏：" + path, Data: map[string]any{"path": path, "recording": true}}, nil
				case "stop":
					r, d, err := c.D.StopRecording()
					c.App.Emit(Event{Type: "devices"})
					if err != nil {
						return nil, err
					}
					st, err := os.Stat(r.Path)
					if err != nil {
						return nil, err
					}
					return &Result{Text: fmt.Sprintf("录屏已保存：%s，%.1f 秒，%s", r, d.Seconds(), size(st.Size())),
						Data: map[string]any{"path": r.Path, "seconds": d.Seconds(), "bytes": st.Size()}}, nil
				}
				if r := c.D.Recording(); r != nil {
					return &Result{Text: fmt.Sprintf("录屏中，已 %.0f 秒：%s", time.Since(r.Started).Seconds(), r.Path), Data: map[string]any{"path": r.Path, "recording": true}}, nil
				}
				return &Result{Text: "没有在录屏", Data: map[string]any{"recording": false}}, nil
			}},
		&Op{Name: "window", Group: "屏幕", Summary: "在电脑上打开投屏窗口给用户看",
			Run: func(c *Call) (*Result, error) {
				return text("投屏窗口已打开"), c.App.OpenWindow(c.D.ID)
			}},
		&Op{Name: "handoff", Group: "屏幕", Core: true, Summary: "请用户亲自操作（登录、验证码、支付、锁屏密码），等用户交还后继续", Timeout: 12 * time.Minute,
			Detail:   "会打开投屏窗口并显示原因。期间 agent 的操作全部暂停，用户点「交还」后本命令才返回。",
			Params:   []Param{{Name: "reason", Type: "string", Desc: "告诉用户要做什么", Required: true, Pos: true, Rest: true}},
			Examples: []string{"xlt handoff 请输入短信验证码 --timeout 300"},
			Run: func(c *Call) (*Result, error) {
				limit := wait(c, 300)
				c.D.SetPaused(true)
				c.App.Handoff(c.D.ID, c.str("reason"))
				defer c.App.Handoff(c.D.ID, "")
				if err := c.App.OpenWindow(c.D.ID); err != nil {
					c.D.SetPaused(false)
					return nil, err
				}
				start := time.Now()
				for c.D.Paused() {
					if time.Since(start) > limit {
						return nil, device.Errf("timeout", "用户在 %.0f 秒内没有交还。手机仍由用户控制", limit.Seconds())
					}
					select {
					case <-c.Done():
						return nil, c.Err()
					case <-time.After(300 * time.Millisecond):
					}
				}
				t, err := c.dump(false, 300, 2000)
				if err != nil {
					return nil, err
				}
				return &Result{Text: "用户已交还。当前界面：\n" + render(t, 40), Data: t}, nil
			}},
		&Op{Name: "takeover", Group: "屏幕", Summary: "暂停或恢复 agent 操作（恢复只能由用户在窗口里点）",
			Params: []Param{{Name: "state", Type: "string", Desc: "on 用户接管，off 交还给 agent", Pos: true, Required: true, Enum: []string{"on", "off"}}},
			Run: func(c *Call) (*Result, error) {
				on := c.str("state") == "on"
				if !on && c.Via != "window" {
					return nil, device.Errf("user_only", "只有用户能在小灵通窗口里交还控制权")
				}
				c.D.SetPaused(on)
				if on {
					return text("已由用户接管，agent 操作暂停"), nil
				}
				return text("已交还给 agent"), nil
			}},
	)
}
