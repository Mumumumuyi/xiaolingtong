package ops

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"xiaolingtong/internal/device"
)

// targetHelp is the one-line grammar shown wherever a target is accepted.
const targetHelp = "目标：文字（登录）、=精确文字、#控件id、.控件类型、编号 e12，或坐标 540,1200 / 50%,80%"

var (
	reRef   = regexp.MustCompile(`^e\d+$`)
	reCoord = regexp.MustCompile(`^(-?\d+(?:\.\d+)?)(%?)\s*[,，]\s*(-?\d+(?:\.\d+)?)(%?)$`)
)

// dump reads the UI. quiet > 0 first waits until the UI has been still for that many milliseconds.
func (c *Call) dump(all bool, quiet, limit int) (*device.Tree, error) {
	var r struct {
		Tree   device.Tree
		Width  int
		Height int
	}
	if _, err := c.D.Call(c, "ui", map[string]any{"all": all, "idle": quiet, "timeout": limit}, &r); err != nil {
		return nil, err
	}
	r.Tree.Width, r.Tree.Height = r.Width, r.Height
	c.D.SetSize(r.Width, r.Height)
	if !all {
		c.D.Refs.Assign(&r.Tree)
	}
	return &r.Tree, nil
}

// match finds the elements a target describes, best matches first. Only the best rank is returned.
func match(t *device.Tree, target string) []*device.Node {
	best := 99
	var out []*device.Node
	add := func(n *device.Node, rank int) {
		// Prefer what reacts to a tap, and apps over the status bar.
		if !n.Has("clickable") && !n.Has("editable") && !n.Has("unchecked") && !n.Has("checked") {
			rank += 1
		}
		if n.Window < len(t.Windows) && t.Windows[n.Window].Type != "app" {
			rank += 20
		}
		if rank < best {
			best, out = rank, nil
		}
		if rank == best {
			out = append(out, n)
		}
	}
	low := strings.ToLower(target)
	for i := range t.Nodes {
		n := &t.Nodes[i]
		switch {
		case reRef.MatchString(target):
			if n.Ref == target {
				return []*device.Node{n}
			}
		case len(target) > 1 && target[0] == '#':
			if strings.EqualFold(n.ID, target[1:]) {
				add(n, 0)
			}
		case len(target) > 1 && target[0] == '.':
			if strings.EqualFold(n.Class, target[1:]) {
				add(n, 0)
			}
		case len(target) > 1 && target[0] == '=':
			if n.Text == target[1:] || n.Desc == target[1:] {
				add(n, 0)
			}
		default:
			text, desc, hint := strings.ToLower(n.Text), strings.ToLower(n.Desc), strings.ToLower(n.Hint)
			switch {
			case text == low || desc == low:
				add(n, 0)
			case hint == low || part(text, low) || part(desc, low):
				add(n, 2)
			case strings.Contains(text, low) || strings.Contains(desc, low) || strings.Contains(hint, low):
				add(n, 4)
			}
		}
	}
	// A text inside a matching clickable parent is the same target.
	var kept []*device.Node
	for _, n := range out {
		dup := false
		for _, k := range kept {
			dup = dup || (k.Window == n.Window && inside(n.Bounds, k.Bounds) && n.Depth > k.Depth)
		}
		if !dup {
			kept = append(kept, n)
		}
	}
	return kept
}

// part matches one of the " | " separated texts a clickable row is named after.
func part(text, want string) bool {
	if !strings.Contains(text, " | ") {
		return false
	}
	for _, p := range strings.Split(text, " | ") {
		if p == want {
			return true
		}
	}
	return false
}

func inside(a, b [4]int) bool { return a[0] >= b[0] && a[1] >= b[1] && a[2] <= b[2] && a[3] <= b[3] }

type point struct {
	x, y int
	node *device.Node
}

func (p point) String() string {
	if p.node != nil {
		return fmt.Sprintf("%s（%d,%d）", line(p.node), p.x, p.y)
	}
	return fmt.Sprintf("坐标 %d,%d", p.x, p.y)
}

// resolve turns a target into a point, waiting for it to appear. index picks one of several matches (1 is the first).
func (c *Call) resolve(target string, index int, wait time.Duration) (point, *device.Tree, error) {
	if m := reCoord.FindStringSubmatch(target); m != nil {
		s, err := c.D.State(c)
		if err != nil {
			return point{}, nil, err
		}
		conv := func(v, pct string, size int) int {
			f, _ := strconv.ParseFloat(v, 64)
			if pct != "" {
				f = f / 100 * float64(size)
			}
			return int(f)
		}
		p := point{x: conv(m[1], m[2], s.Width), y: conv(m[3], m[4], s.Height)}
		if p.x < 0 || p.y < 0 || p.x >= s.Width || p.y >= s.Height {
			return p, nil, bad("坐标 %d,%d 超出屏幕 %dx%d", p.x, p.y, s.Width, s.Height)
		}
		return p, nil, nil
	}
	deadline := time.Now().Add(wait)
	for {
		t, err := c.dump(false, 0, 0)
		if err != nil {
			return point{}, nil, err
		}
		found := match(t, target)
		if index > 0 && index <= len(found) {
			found = found[index-1 : index]
		} else if index > len(found) && len(found) > 0 {
			return point{}, t, device.Errf("not_found", "%q 只有 %d 个匹配，没有第 %d 个", target, len(found), index)
		}
		if len(found) == 1 {
			x, y := found[0].Center()
			return point{x, y, found[0]}, t, nil
		}
		if len(found) > 1 {
			var l []string
			for i, n := range found[:min(8, len(found))] {
				l = append(l, fmt.Sprintf("  %d. %s", i+1, line(n)))
			}
			return point{}, t, device.Errf("ambiguous", "%q 匹配到 %d 个元素，请用编号或 --index 指定：\n%s", target, len(found), strings.Join(l, "\n"))
		}
		if time.Now().After(deadline) {
			if reRef.MatchString(target) {
				return point{}, t, device.Errf("stale_ref", "编号 %s 对应的元素已经不在屏幕上。当前界面：\n%s", target, render(t, 25))
			}
			return point{}, t, device.Errf("not_found", "屏幕上找不到 %q。当前界面：\n%s", target, render(t, 25))
		}
		select {
		case <-c.Done():
			return point{}, t, c.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// line renders one element.
func line(n *device.Node) string {
	s := n.Ref
	if s == "" {
		s = strings.Repeat(" ", min(n.Depth, 20)) + "-"
	}
	s += " " + n.Class
	if n.Text != "" {
		s += fmt.Sprintf(" %q", cut(n.Text, 120))
	}
	if n.Desc != "" && n.Desc != n.Text {
		s += fmt.Sprintf(" desc=%q", cut(n.Desc, 80))
	}
	if n.Hint != "" && n.Hint != n.Text {
		s += fmt.Sprintf(" hint=%q", cut(n.Hint, 60))
	}
	if n.ID != "" {
		s += " #" + n.ID
	}
	s += fmt.Sprintf(" [%d,%d,%d,%d]", n.Bounds[0], n.Bounds[1], n.Bounds[2], n.Bounds[3])
	for _, f := range n.Flags {
		s += " " + f
	}
	return s
}

func cut(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", "⏎")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// render lists elements grouped by window. limit 0 means all.
func render(t *device.Tree, limit int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "前台 %s，屏幕 %dx%d\n", t.Pkg, t.Width, t.Height)
	count := 0
	for w, win := range t.Windows {
		if bar(t, win) {
			continue
		}
		if win.Type == "keyboard" {
			fmt.Fprintf(&b, "[keyboard %s] 输入法已弹出，key back 可收起\n", win.Pkg)
		}
		first := true
		for i := range t.Nodes {
			n := &t.Nodes[i]
			if n.Window != w {
				continue
			}
			if limit > 0 && count >= limit {
				fmt.Fprintf(&b, "…还有 %d 个元素，用 ui 查看全部\n", len(t.Nodes)-count)
				return strings.TrimSpace(b.String())
			}
			if first && win.Type != "keyboard" {
				first = false
				fmt.Fprintf(&b, "[%s %s%s]\n", win.Type, win.Pkg, titled(win.Title))
			}
			b.WriteString(line(n) + "\n")
			count++
		}
	}
	if count == 0 {
		b.WriteString("没有可读取的控件。这个画面可能是游戏、视频或自绘界面，请改用 screenshot 看图，再用坐标操作\n")
	}
	if t.Truncated {
		b.WriteString("（元素过多，已截断）\n")
	}
	return strings.TrimSpace(b.String())
}

// bar reports whether a window is the status or navigation bar, which is noise unless someone looks for it.
func bar(t *device.Tree, w device.Window) bool {
	return w.Type == "system" && !w.Active && w.Bounds[3]-w.Bounds[1] < t.Height/10
}

func titled(s string) string {
	if s == "" {
		return ""
	}
	return " " + strconv.Quote(cut(s, 40))
}

func hasKeyboard(t *device.Tree) bool {
	for _, w := range t.Windows {
		if w.Type == "keyboard" {
			return true
		}
	}
	return false
}

// size renders a byte count.
func size(n int64) string {
	if n < 1e6 {
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1e6)
}

// change compares two snapshots and describes what appeared and disappeared.
func change(a, b *device.Tree) (string, map[string]any) {
	index := func(t *device.Tree) map[string]*device.Node {
		m := map[string]*device.Node{}
		for i := range t.Nodes {
			n := &t.Nodes[i]
			if n.Window < len(t.Windows) && t.Windows[n.Window].Pkg == "com.android.systemui" && t.Pkg != "com.android.systemui" && !t.Windows[n.Window].Active {
				continue // clock, signal and battery changes are noise
			}
			m[n.Ref+"\x00"+strings.Join(n.Flags, ",")] = n
		}
		return m
	}
	ia, ib := index(a), index(b)
	var added, removed []string
	for i := range b.Nodes {
		n := &b.Nodes[i]
		k := n.Ref + "\x00" + strings.Join(n.Flags, ",")
		if ib[k] != nil && ia[k] == nil {
			added = append(added, line(n))
		}
	}
	for i := range a.Nodes {
		n := &a.Nodes[i]
		k := n.Ref + "\x00" + strings.Join(n.Flags, ",")
		if ia[k] != nil && ib[k] == nil {
			removed = append(removed, strings.TrimSpace(n.Ref+" "+n.Class+" "+cut(n.Label(), 40)))
		}
	}
	data := map[string]any{"added": added, "removed": removed, "package": b.Pkg, "package_changed": a.Pkg != b.Pkg}
	var s strings.Builder
	if a.Pkg != b.Pkg {
		fmt.Fprintf(&s, "前台应用：%s → %s\n", a.Pkg, b.Pkg)
	}
	data["keyboard"] = hasKeyboard(b)
	if ka, kb := hasKeyboard(a), hasKeyboard(b); ka != kb {
		s.WriteString(map[bool]string{true: "输入法已弹出\n", false: "输入法已收起\n"}[kb])
	}
	if len(added) == 0 && len(removed) == 0 {
		if s.Len() == 0 {
			return "界面没有变化", data
		}
		return strings.TrimSpace(s.String()), data
	}
	if len(added) > 0 {
		fmt.Fprintf(&s, "新出现 %d 个：\n", len(added))
		for _, l := range added[:min(25, len(added))] {
			s.WriteString("+ " + l + "\n")
		}
		if len(added) > 25 {
			fmt.Fprintf(&s, "  …还有 %d 个，用 ui 查看\n", len(added)-25)
		}
	}
	if len(removed) > 0 {
		names := removed[:min(8, len(removed))]
		fmt.Fprintf(&s, "消失 %d 个：%s", len(removed), strings.Join(names, "；"))
		if len(removed) > 8 {
			s.WriteString("…")
		}
	}
	return strings.TrimSpace(s.String()), data
}

// act performs an action and reports how the UI changed, unless the caller asked for quick mode.
// before may be nil when no snapshot was taken yet.
func (c *Call) act(what string, before *device.Tree, do func() error) (*Result, error) {
	quick := c.on("quick")
	if before == nil && !quick {
		var err error
		if before, err = c.dump(false, 0, 0); err != nil {
			return nil, err
		}
	}
	if err := do(); err != nil {
		return nil, err
	}
	if quick {
		return &Result{Text: what}, nil
	}
	// Give the app a moment to react before waiting for it to become still again.
	time.Sleep(150 * time.Millisecond)
	after, err := c.dump(false, 300, 2500)
	if err != nil {
		return &Result{Text: what + "\n（已执行，但读取新界面失败：" + err.Error() + "）"}, nil
	}
	s, data := change(before, after)
	return &Result{Text: what + "\n" + s, Data: data}, nil
}

// gesture plays touch paths and shows them in the mirror window.
func (c *Call) gesture(pointers [][][3]int) error {
	w, h := c.D.Size()
	c.App.Emit(Event{Type: "touch", Device: c.D.ID, Data: map[string]any{"pointers": pointers, "width": w, "height": h}})
	return c.send("gesture", map[string]any{"pointers": pointers})
}

// send passes one input operation to the phone. An agent's input stops as soon as the user takes over.
func (c *Call) send(op string, args map[string]any) error {
	if c.Via == "window" {
		_, err := c.D.Call(c, op, args, nil)
		return err
	}
	return c.D.Input(c, op, args, nil)
}
