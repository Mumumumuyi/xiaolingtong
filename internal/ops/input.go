package ops

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"xiaolingtong/internal/device"
)

var (
	pQuick  = Param{Name: "quick", Type: "bool", Desc: "不等待也不返回界面变化，最快"}
	pIndex  = Param{Name: "index", Type: "int", Desc: "有多个匹配时选第几个（从 1 开始）"}
	pTarget = Param{Name: "target", Type: "string", Desc: targetHelp, Required: true, Pos: true}
)

// keyCodes maps names to Android key codes. Any other key can be given by number.
var keyCodes = map[string]int{
	"home": 3, "back": 4, "call": 5, "endcall": 6, "up": 19, "down": 20, "left": 21, "right": 22, "center": 23,
	"volume_up": 24, "volume_down": 25, "power": 26, "camera": 27, "tab": 61, "space": 62, "enter": 66, "del": 67,
	"delete": 67, "backspace": 67, "menu": 82, "search": 84, "play_pause": 85, "media_stop": 86, "next": 87, "previous": 88,
	"page_up": 92, "page_down": 93, "escape": 111, "forward_del": 112, "move_home": 122, "move_end": 123, "mute": 164,
	"recents": 187, "app_switch": 187, "brightness_down": 220, "brightness_up": 221, "sleep": 223, "wakeup": 224,
	"cut": 277, "copy": 278, "paste": 279, "all_apps": 284,
}

// parseKey understands "back", "66" and combinations such as "ctrl+a".
func parseKey(s string) (code, meta int, err error) {
	for _, part := range strings.Split(strings.ToLower(strings.ReplaceAll(s, "-", "_")), "+") {
		switch part {
		case "ctrl":
			meta |= 0x3000
			continue
		case "shift":
			meta |= 0x41
			continue
		case "alt":
			meta |= 0x12
			continue
		}
		part = strings.TrimPrefix(part, "keycode_")
		if len(part) == 1 && part[0] >= 'a' && part[0] <= 'z' {
			code = 29 + int(part[0]-'a')
		} else if v, ok := keyCodes[part]; ok {
			code = v
		} else if n, e := strconv.Atoi(part); e == nil && n > 0 {
			code = n
		} else {
			return 0, 0, bad("不认识按键 %q。常用：home back recents enter del volume_up volume_down power，或用 Android 键码数字", s)
		}
	}
	if code == 0 {
		return 0, 0, bad("按键 %q 不完整", s)
	}
	return code, meta, nil
}

func wait(c *Call, def float64) time.Duration {
	t := def
	if c.has("timeout") {
		t = c.flt("timeout")
	}
	return time.Duration(t * float64(time.Second))
}

func init() {
	register(
		&Op{Name: "ui", Group: "看", Core: true, Summary: "读取当前界面的控件列表（比截图更快更省）",
			Detail: "每个元素一行：编号、类型、文字、#控件id、[左,上,右,下]、状态。编号在元素消失前一直有效，可直接用于 tap 等操作。",
			Params: []Param{
				{Name: "find", Type: "string", Pos: true, Desc: "只列出匹配的元素，写法同 tap 的目标"},
				{Name: "all", Type: "bool", Desc: "包含没有文字也不能点的布局节点（调试布局用）"},
			},
			Examples: []string{"xlt ui", "xlt ui 登录"},
			Run: func(c *Call) (*Result, error) {
				t, err := c.dump(c.on("all"), 0, 0)
				if err != nil {
					return nil, err
				}
				if f := c.str("find"); f != "" {
					ns := match(t, f)
					if len(ns) == 0 {
						return nil, device.Errf("not_found", "屏幕上找不到 %q。当前界面：\n%s", f, render(t, 25))
					}
					var l []string
					for _, n := range ns {
						l = append(l, line(n))
					}
					return &Result{Text: strings.Join(l, "\n"), Data: ns}, nil
				}
				return &Result{Text: render(t, 0), Data: t}, nil
			}},
		&Op{Name: "tap", Group: "操作", Core: true, Acts: true, Summary: "点击元素或坐标，返回界面变化",
			Detail: "目标还没出现时会自动等待（默认 3 秒）。有多个同样的匹配时不会乱点，而是列出来让你选。",
			Params: []Param{pTarget, pIndex,
				{Name: "count", Type: "int", Desc: "连点次数，2 为双击", Default: 1.0},
				{Name: "hold", Type: "int", Desc: "按住的毫秒数", Default: 0.0}, pQuick},
			Examples: []string{"xlt tap 登录", "xlt tap '#btn_ok'", "xlt tap e12", "xlt tap 540,1200", "xlt tap 图片 --count 2"},
			Run:      func(c *Call) (*Result, error) { return tap(c, c.num("hold"), "点击") }},
		&Op{Name: "long-press", Group: "操作", Acts: true, Summary: "长按元素或坐标",
			Params:   []Param{pTarget, pIndex, {Name: "hold", Type: "int", Desc: "按住的毫秒数", Default: 800.0}, pQuick},
			Examples: []string{"xlt long-press 消息"},
			Run:      func(c *Call) (*Result, error) { return tap(c, c.num("hold"), "长按") }},
		&Op{Name: "type", Group: "操作", Core: true, Acts: true, Secret: "text", Summary: "输入文字，支持中文和表情",
			Detail: "默认直接写入输入框，不受中文输入法影响；写不进去时自动改用粘贴（会恢复原剪贴板）。日志只记字数，不记内容。",
			Params: []Param{
				{Name: "text", Type: "string", Desc: "要输入的文字", Required: true, Pos: true},
				{Name: "into", Type: "string", Desc: "先点这个输入框，写法同 tap 的目标"},
				{Name: "replace", Type: "bool", Desc: "先清空原有内容"},
				{Name: "enter", Type: "bool", Desc: "输完按回车"},
				{Name: "mode", Type: "string", Desc: "输入方式", Enum: []string{"auto", "set", "paste", "keys"}, Default: "auto"}, pQuick},
			Examples: []string{"xlt type 你好 --into '#search' --enter", "xlt type 13800000000 --into 手机号 --replace"},
			Run: func(c *Call) (*Result, error) {
				var before *device.Tree
				what := fmt.Sprintf("已输入 %d 个字", len([]rune(c.str("text"))))
				if into := c.str("into"); into != "" {
					p, t, err := c.resolve(into, 0, wait(c, 3))
					if err != nil {
						return nil, err
					}
					before = t
					if p.node == nil || !p.node.Has("focused") {
						if err := c.gesture(taps(p.x, p.y, 1, 0)); err != nil {
							return nil, err
						}
						if err := waitFocus(c); err != nil {
							return nil, err
						}
					}
					what += "到 " + p.String()
				}
				return c.act(what, before, func() error {
					err := c.send("text", map[string]any{"text": c.str("text"), "replace": c.on("replace"), "mode": c.str("mode")})
					if err == nil && c.on("enter") {
						err = c.send("key", map[string]any{"code": 66})
					}
					return err
				})
			}},
		&Op{Name: "key", Group: "操作", Core: true, Acts: true, Summary: "按键：home、back、recents、enter、volume_up、power、ctrl+a 等",
			Params: []Param{
				{Name: "key", Type: "string", Desc: "按键名、组合键或 Android 键码", Required: true, Pos: true},
				{Name: "count", Type: "int", Desc: "按几次", Default: 1.0},
				{Name: "hold", Type: "int", Desc: "按住的毫秒数", Default: 0.0}, pQuick},
			Examples: []string{"xlt key back", "xlt key volume_down --count 3", "xlt key ctrl+a"},
			Run: func(c *Call) (*Result, error) {
				code, meta, err := parseKey(c.str("key"))
				if err != nil {
					return nil, err
				}
				if code == 26 || code == 223 {
					if err := c.mayLock(); err != nil {
						return nil, err
					}
				}
				return c.act("已按 "+c.str("key"), nil, func() error {
					return c.send("key", map[string]any{"code": code, "meta": meta, "count": max(1, c.num("count")), "hold": c.num("hold")})
				})
			}},
		&Op{Name: "swipe", Group: "操作", Core: true, Acts: true, Summary: "从一点滑到另一点，或按方向滑动",
			Detail: "方向指手指移动的方向：向上滑（up）会看到下面的内容。想按内容找东西用 scroll-to。",
			Params: []Param{
				{Name: "from", Type: "string", Desc: "方向 up/down/left/right，或起点（写法同 tap 的目标）", Required: true, Pos: true},
				{Name: "to", Type: "string", Desc: "终点；起点是方向时不用填", Pos: true},
				{Name: "in", Type: "string", Desc: "按方向滑动时，只在这个元素里滑"},
				{Name: "duration", Type: "int", Desc: "毫秒；越短越像快速甩动", Default: 350.0},
				{Name: "hold", Type: "int", Desc: "滑动前先按住的毫秒数，拖动图标时用", Default: 0.0}, pQuick},
			Examples: []string{"xlt swipe up", "xlt swipe left --in '#banner'", "xlt swipe 100,500 900,500", "xlt swipe 图标A 图标B --hold 800 --duration 900"},
			Run: func(c *Call) (*Result, error) {
				from, to := c.str("from"), c.str("to")
				var a, b point
				var before *device.Tree
				var err error
				if to == "" {
					area, t, err := c.area(c.str("in"))
					if err != nil {
						return nil, err
					}
					before = t
					if a, b, err = direction(from, area); err != nil {
						return nil, err
					}
				} else {
					if a, before, err = c.resolve(from, 0, wait(c, 3)); err != nil {
						return nil, err
					}
					if b, _, err = c.resolve(to, 0, wait(c, 3)); err != nil {
						return nil, err
					}
				}
				hold, dur := c.num("hold"), max(20, c.num("duration"))
				path := [][3]int{{0, a.x, a.y}}
				if hold > 0 {
					path = append(path, [3]int{hold, a.x, a.y})
				}
				path = append(path, [3]int{hold + dur, b.x, b.y})
				return c.act(fmt.Sprintf("已从 %d,%d 滑到 %d,%d", a.x, a.y, b.x, b.y), before, func() error {
					return c.gesture([][][3]int{path})
				})
			}},
		&Op{Name: "scroll-to", Group: "操作", Core: true, Acts: true, Summary: "滚动列表直到目标出现", Timeout: 2 * time.Minute,
			Params: []Param{pTarget,
				{Name: "direction", Type: "string", Desc: "往哪边找", Enum: []string{"down", "up", "right", "left"}, Default: "down"},
				{Name: "in", Type: "string", Desc: "在哪个列表里滚动，写法同 tap 的目标"},
				{Name: "max", Type: "int", Desc: "最多滚动几屏", Default: 20.0}},
			Examples: []string{"xlt scroll-to 关于手机"},
			Run:      scrollTo},
		&Op{Name: "pinch", Group: "操作", Acts: true, Summary: "双指缩放",
			Params: []Param{
				{Name: "direction", Type: "string", Desc: "in 缩小，out 放大", Required: true, Pos: true, Enum: []string{"in", "out"}},
				{Name: "at", Type: "string", Desc: "中心点，写法同 tap 的目标", Default: "50%,50%"}, pQuick},
			Examples: []string{"xlt pinch out --at '#map'"},
			Run: func(c *Call) (*Result, error) {
				p, before, err := c.resolve(c.str("at"), 0, wait(c, 3))
				if err != nil {
					return nil, err
				}
				s, err := c.D.State(c)
				if err != nil {
					return nil, err
				}
				r := min(s.Width, s.Height) / 3
				r = min(r, p.x, s.Width-1-p.x)
				if r < 60 {
					return nil, bad("缩放中心离屏幕边缘太近")
				}
				a, b := 40, r
				if c.str("direction") == "in" {
					a, b = r, 40
				}
				return c.act("已缩放", before, func() error {
					return c.gesture([][][3]int{{{0, p.x - a, p.y}, {400, p.x - b, p.y}}, {{0, p.x + a, p.y}, {400, p.x + b, p.y}}})
				})
			}},
		&Op{Name: "gesture", Group: "操作", Acts: true, Summary: "自定义多指手势",
			Detail:   "pointers 是触点数组，每个触点是 [毫秒, x, y] 的路径，坐标为屏幕像素。",
			Params:   []Param{{Name: "pointers", Type: "list", Desc: "例如 [[[0,100,900],[300,900,900]]]", Required: true, Pos: true}, pQuick},
			Examples: []string{"xlt gesture '[[[0,200,1200],[200,540,900],[400,880,1200]]]'"},
			Run: func(c *Call) (*Result, error) {
				var ps [][][3]int
				b, _ := json.Marshal(c.list("pointers"))
				if err := json.Unmarshal(b, &ps); err != nil {
					return nil, bad("pointers 格式不对：%v", err)
				}
				for _, p := range ps {
					if len(p) == 0 {
						return nil, bad("每个触点至少要有一个 [毫秒, x, y]")
					}
					for i := 1; i < len(p); i++ {
						if p[i][0] <= p[i-1][0] {
							return nil, bad("路径里的毫秒必须递增")
						}
					}
				}
				return c.act("手势已执行", nil, func() error { return c.gesture(ps) })
			}},
		&Op{Name: "wait", Group: "看", Core: true, Summary: "等待元素出现、消失，或界面静止", Timeout: 2 * time.Minute,
			Params: []Param{
				{Name: "target", Type: "string", Desc: targetHelp + "；不填则等界面静止", Pos: true},
				{Name: "gone", Type: "bool", Desc: "改为等它消失"},
				{Name: "app", Type: "string", Desc: "等这个包名的应用到前台"}},
			Examples: []string{"xlt wait 首页 --timeout 15", "xlt wait 加载中 --gone", "xlt wait"},
			Run: func(c *Call) (*Result, error) {
				target, app, gone := c.str("target"), c.str("app"), c.on("gone")
				limit := wait(c, 10)
				start := time.Now()
				if target == "" && app == "" {
					t, err := c.dump(false, 500, int(limit.Milliseconds()))
					if err != nil {
						return nil, err
					}
					return &Result{Text: fmt.Sprintf("等待了 %.1f 秒\n%s", time.Since(start).Seconds(), render(t, 40)), Data: t}, nil
				}
				for {
					t, err := c.dump(false, 0, 0)
					if err != nil {
						return nil, err
					}
					ok := app == "" || t.Pkg == app
					var found []*device.Node
					if target != "" {
						found = match(t, target)
						ok = ok && (len(found) > 0) != gone
					}
					if ok {
						s := fmt.Sprintf("等到了，用时 %.1f 秒", time.Since(start).Seconds())
						if len(found) > 0 {
							s += "\n" + line(found[0])
						}
						return &Result{Text: s, Data: found}, nil
					}
					if time.Since(start) > limit {
						want := strconv.Quote(target)
						if app != "" {
							want = app
						}
						if gone {
							want += " 消失"
						}
						return nil, device.Errf("timeout", "等了 %.0f 秒也没有等到 %s。当前界面：\n%s", limit.Seconds(), want, render(t, 25))
					}
					time.Sleep(200 * time.Millisecond)
				}
			}},
		&Op{Name: "clipboard", Group: "操作", Secret: "text", Summary: "读取或设置手机剪贴板",
			Params:   []Param{{Name: "text", Type: "string", Desc: "要写入的文字；不填则读取", Pos: true, Rest: true}},
			Examples: []string{"xlt clipboard", "xlt clipboard 要复制的文字"},
			Run: func(c *Call) (*Result, error) {
				if c.has("text") {
					_, err := c.D.Call(c, "clip_set", map[string]any{"text": c.str("text")}, nil)
					return text("已写入手机剪贴板"), err
				}
				var r struct{ Text string }
				if _, err := c.D.Call(c, "clip_get", nil, &r); err != nil {
					return nil, err
				}
				if r.Text == "" {
					return &Result{Text: "（剪贴板为空）", Data: ""}, nil
				}
				return &Result{Text: r.Text, Data: r.Text}, nil
			}},
		&Op{Name: "batch", Group: "操作", Core: true, Secret: "steps", Summary: "一次执行多步，省去往返时间", Timeout: 5 * time.Minute,
			Detail: "每步写法和命令行一样（不带 xlt），也可以是 {\"op\":…,\"args\":{…}}。某步失败就停下并说明停在哪一步。",
			Params: []Param{
				{Name: "steps", Type: "list", Desc: "步骤列表", Required: true, Pos: true, Rest: true},
				{Name: "keep_going", Type: "bool", Desc: "某步失败也继续"}},
			Examples: []string{`xlt batch "launch com.example.app" "tap 登录" "type user1 --into '#name'" "wait 首页"`},
			Run:      batch},
	)
}

// taps builds consecutive taps. The pauses are within what Android accepts as a double tap.
func taps(x, y, count, hold int) [][][3]int {
	hold = max(hold, 40)
	var out [][][3]int
	for i := 0; i < count; i++ {
		t := i * (hold + 100)
		out = append(out, [][3]int{{t, x, y}, {t + hold, x, y}})
	}
	return out
}

func tap(c *Call, hold int, verb string) (*Result, error) {
	p, before, err := c.resolve(c.str("target"), c.num("index"), wait(c, 3))
	if err != nil {
		return nil, err
	}
	count := min(max(1, c.num("count")), 10)
	if p.node != nil && p.node.Has("disabled") {
		verb = "（该元素是禁用状态）" + verb
	}
	return c.act(fmt.Sprintf("已%s %s", verb, p), before, func() error {
		return c.gesture(taps(p.x, p.y, count, hold))
	})
}

func waitFocus(c *Call) error {
	for i := 0; i < 15; i++ {
		time.Sleep(100 * time.Millisecond)
		t, err := c.dump(false, 0, 0)
		if err != nil {
			return err
		}
		for k := range t.Nodes {
			if t.Nodes[k].Has("editable") && t.Nodes[k].Has("focused") {
				return nil
			}
		}
	}
	return nil // some fields, for example in web pages, never report focus; typing will tell
}

// area returns the region to swipe in: a named element, else the largest scrollable one, else the screen.
func (c *Call) area(in string) ([4]int, *device.Tree, error) {
	if in != "" {
		p, t, err := c.resolve(in, 0, wait(c, 3))
		if err != nil {
			return [4]int{}, nil, err
		}
		if p.node == nil {
			return [4]int{}, nil, bad("--in 需要一个元素，不能是坐标")
		}
		return p.node.Bounds, t, nil
	}
	t, err := c.dump(false, 0, 0)
	if err != nil {
		return [4]int{}, nil, err
	}
	best := [4]int{0, t.Height / 8, t.Width, t.Height * 7 / 8}
	size := 0
	for i := range t.Nodes {
		n := &t.Nodes[i]
		a := (n.Bounds[2] - n.Bounds[0]) * (n.Bounds[3] - n.Bounds[1])
		if n.Has("scrollable") && a > size && n.Window < len(t.Windows) && t.Windows[n.Window].Type == "app" {
			size, best = a, n.Bounds
		}
	}
	return best, t, nil
}

func direction(dir string, r [4]int) (a, b point, err error) {
	cx, cy := (r[0]+r[2])/2, (r[1]+r[3])/2
	dx, dy := (r[2]-r[0])*3/10, (r[3]-r[1])*3/10
	switch dir {
	case "up":
		return point{x: cx, y: cy + dy}, point{x: cx, y: cy - dy}, nil
	case "down":
		return point{x: cx, y: cy - dy}, point{x: cx, y: cy + dy}, nil
	case "left":
		return point{x: cx + dx, y: cy}, point{x: cx - dx, y: cy}, nil
	case "right":
		return point{x: cx - dx, y: cy}, point{x: cx + dx, y: cy}, nil
	}
	return a, b, bad("滑动方向只能是 up/down/left/right，或者同时给出起点和终点")
}

func scrollTo(c *Call) (*Result, error) {
	target := c.str("target")
	finger := map[string]string{"down": "up", "up": "down", "right": "left", "left": "right"}[c.str("direction")]
	last := ""
	for i := 0; ; i++ {
		t, err := c.dump(false, 0, 0)
		if err != nil {
			return nil, err
		}
		if found := match(t, target); len(found) > 0 {
			return &Result{Text: fmt.Sprintf("滚动 %d 屏后找到：\n%s", i, line(found[0])), Data: found[0]}, nil
		}
		if hasKeyboard(t) && i == 0 {
			// It covers most of the list. Back only closes the keyboard here.
			if err := c.send("key", map[string]any{"code": 4}); err != nil {
				return nil, err
			}
			time.Sleep(400 * time.Millisecond)
			if t, err = c.dump(false, 250, 1500); err != nil {
				return nil, err
			}
			if found := match(t, target); len(found) > 0 {
				return &Result{Text: "收起输入法后找到：" + line(found[0]), Data: found[0]}, nil
			}
		}
		now := ""
		for k := range t.Nodes {
			now += t.Nodes[k].Ref + fmt.Sprint(t.Nodes[k].Bounds)
		}
		if now == last || i >= c.num("max") {
			why := "已经到头"
			if now != last {
				why = fmt.Sprintf("已滚动 %d 屏", i)
			}
			return nil, device.Errf("not_found", "%s，仍没找到 %q。当前界面：\n%s", why, target, render(t, 25))
		}
		last = now
		r, _, err := c.area(c.str("in"))
		if err != nil {
			return nil, err
		}
		a, b, err := direction(finger, r)
		if err != nil {
			return nil, err
		}
		// Pausing at the end stops the fling, so nothing is skipped.
		if err := c.gesture([][][3]int{{{0, a.x, a.y}, {350, b.x, b.y}, {500, b.x, b.y}}}); err != nil {
			return nil, err
		}
		time.Sleep(120 * time.Millisecond)
		if _, err := c.dump(false, 250, 1500); err != nil {
			return nil, err
		}
	}
}

func batch(c *Call) (*Result, error) {
	steps := c.list("steps")
	if len(steps) > 100 {
		return nil, bad("一次最多 100 步")
	}
	var texts []string
	var data []any
	failed := 0
	for i, s := range steps {
		name, args, err := parseStep(s)
		var r *Result
		if err == nil {
			if o := Find(name); o != nil && o.Name == "batch" {
				err = bad("batch 里不能再嵌套 batch")
			} else {
				if o != nil && !o.NoDevice && args["device"] == nil {
					args["device"] = c.D.ID
				}
				r, err = c.App.Run(c, "batch", name, args)
			}
		}
		label := fmt.Sprintf("%d. %s", i+1, name)
		if err != nil {
			e := AsError(err)
			texts = append(texts, label+" 失败："+e.Msg)
			data = append(data, map[string]any{"op": name, "ok": false, "code": e.Code, "error": e.Msg})
			failed++
			if !c.on("keep_going") {
				return nil, &device.Error{Code: e.Code, Data: data,
					Msg: fmt.Sprintf("第 %d 步（共 %d 步）失败，后面的没有执行\n%s", i+1, len(steps), strings.Join(texts, "\n"))}
			}
			continue
		}
		texts = append(texts, label+"："+r.Text)
		data = append(data, map[string]any{"op": name, "ok": true, "text": r.Text, "data": r.Data})
	}
	return &Result{Text: fmt.Sprintf("%d 步完成，%d 步失败\n%s", len(steps)-failed, failed, strings.Join(texts, "\n")), Data: data}, nil
}

func parseStep(s any) (string, map[string]any, error) {
	if m, ok := s.(map[string]any); ok {
		name, _ := m["op"].(string)
		args, _ := m["args"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		if name == "" {
			return "", nil, bad("步骤缺少 op")
		}
		return name, args, nil
	}
	words, err := SplitWords(fmt.Sprint(s))
	if err != nil {
		return fmt.Sprint(s), nil, err
	}
	if len(words) > 0 && words[0] == "xlt" {
		words = words[1:]
	}
	if len(words) == 0 {
		return "", nil, bad("空步骤")
	}
	o := Find(words[0])
	if o == nil {
		return words[0], nil, device.Errf("unknown_op", "没有功能 %q。%s", words[0], suggest(words[0]))
	}
	args, err := o.ParseArgs(words[1:])
	return o.Name, args, err
}
