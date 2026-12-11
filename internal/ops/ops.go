// Package ops defines every function of 小灵通 exactly once. The CLI, HTTP API, MCP server and the agent
// manual are all generated from the table in this package.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"xiaolingtong/internal/device"
)

// Param describes one argument.
type Param struct {
	Name     string
	Type     string // string, int, number, bool, list
	Desc     string
	Required bool
	Default  any
	Pos      bool // may be given without its name on the command line, in table order
	Rest     bool // takes all remaining words of the command line
	Enum     []string
}

// Danger levels.
const (
	Safe     = 0
	Risky    = 1 // loses data on the phone: needs confirm, unless the phone is trusted
	Critical = 2 // interrupts everyone using the phone: always needs confirm
)

// Op is one function.
type Op struct {
	Name     string
	Group    string
	Summary  string
	Detail   string
	Params   []Param
	Examples []string
	Danger   int
	Acts     bool // changes the phone's screen: agents take turns
	NoDevice bool
	Core     bool // listed as its own MCP tool
	Secret   string
	Timeout  time.Duration
	Run      func(*Call) (*Result, error)
}

// Result of an operation.
type Result struct {
	Text  string `json:"text"`           // what an agent or human reads
	Data  any    `json:"data,omitempty"` // the same for programs
	Image []byte `json:"-"`
	Mime  string `json:"-"`
}

// Call is one invocation.
type Call struct {
	context.Context
	App  *App
	D    *device.Device
	Args map[string]any
	// Via tells where the call came from (cli, http, mcp, window).
	Via string
	// confirmed is set when the caller passed confirm=true.
	confirmed bool
}

func text(format string, a ...any) *Result { return &Result{Text: fmt.Sprintf(format, a...)} }

func (c *Call) str(k string) string { s, _ := c.Args[k].(string); return s }
func (c *Call) num(k string) int    { f, _ := c.Args[k].(float64); return int(f) }
func (c *Call) flt(k string) float64 {
	f, _ := c.Args[k].(float64)
	return f
}
func (c *Call) on(k string) bool    { b, _ := c.Args[k].(bool); return b }
func (c *Call) has(k string) bool   { _, ok := c.Args[k]; return ok }
func (c *Call) list(k string) []any { l, _ := c.Args[k].([]any); return l }

func bad(format string, a ...any) error { return device.Errf("bad_args", format, a...) }

var table []*Op

func register(list ...*Op) { table = append(table, list...) }

var aliases = map[string]string{
	"screen-off": "blackout", "click": "tap", "press": "key", "input": "type", "shot": "screenshot", "tree": "ui",
	"start": "launch", "kill": "stop", "log": "logs", "logcat": "logs", "list": "devices", "dump": "ui", "open-url": "open",
}

// Find returns an operation by name or alias.
func Find(name string) *Op {
	name = strings.ReplaceAll(strings.ToLower(name), "_", "-")
	if a := aliases[name]; a != "" {
		name = a
	}
	for _, o := range table {
		if o.Name == name {
			return o
		}
	}
	return nil
}

// Common arguments accepted by every operation.
var Common = []Param{
	{Name: "device", Type: "string", Desc: "手机序列号或名称；只连一台时不用填"},
	{Name: "confirm", Type: "bool", Desc: "确认执行危险操作"},
	{Name: "timeout", Type: "number", Desc: "最长等待秒数"},
}

func (o *Op) param(name string) *Param {
	for i := range o.Params {
		if o.Params[i].Name == name {
			return &o.Params[i]
		}
	}
	for i := range Common {
		if Common[i].Name == name {
			return &Common[i]
		}
	}
	return nil
}

func convert(p *Param, v any) (any, error) {
	s, isStr := v.(string)
	switch p.Type {
	case "string":
		switch x := v.(type) {
		case string:
			if len(p.Enum) > 0 {
				for _, e := range p.Enum {
					if x == e {
						return x, nil
					}
				}
				return nil, bad("%s 只能是 %s，收到 %q", p.Name, strings.Join(p.Enum, " / "), x)
			}
			return x, nil
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64), nil
		case bool:
			return strconv.FormatBool(x), nil
		}
	case "int", "number":
		f, ok := v.(float64)
		if isStr {
			var err error
			f, err = strconv.ParseFloat(s, 64)
			ok = err == nil
		}
		if ok && !math.IsNaN(f) && !math.IsInf(f, 0) && (p.Type == "number" || f == math.Trunc(f)) {
			return f, nil
		}
	case "bool":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		switch strings.ToLower(s) {
		case "true", "1", "yes", "on":
			return true, nil
		case "false", "0", "no", "off":
			return false, nil
		}
	case "list":
		if l, ok := v.([]any); ok {
			return l, nil
		}
		if isStr && strings.HasPrefix(strings.TrimSpace(s), "[") {
			var l []any
			if err := json.Unmarshal([]byte(s), &l); err == nil {
				return l, nil
			}
		}
		if isStr && s != "" {
			return []any{s}, nil
		}
	}
	return nil, bad("参数 %s 需要 %s 类型，收到 %v", p.Name, p.Type, v)
}

// Prepare checks and converts arguments and fills in defaults.
func (o *Op) Prepare(in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range in {
		k = strings.ReplaceAll(k, "-", "_")
		p := o.param(k)
		if p == nil {
			var names []string
			for _, p := range o.Params {
				names = append(names, p.Name)
			}
			return nil, bad("%s 没有参数 %q，可用：%s", o.Name, k, strings.Join(names, "、"))
		}
		if v == nil {
			continue
		}
		x, err := convert(p, v)
		if err != nil {
			return nil, err
		}
		out[k] = x
	}
	for _, p := range o.Params {
		if _, ok := out[p.Name]; ok {
			continue
		}
		if p.Required {
			return nil, bad("%s 缺少参数 %s（%s）。用法：%s", o.Name, p.Name, p.Desc, o.Usage())
		}
		if p.Default != nil {
			out[p.Name] = p.Default
		}
	}
	return out, nil
}

// Usage is the command line synopsis.
func (o *Op) Usage() string {
	s := "xlt " + o.Name
	for _, p := range o.Params {
		n := p.Name
		if p.Rest {
			n += "..."
		}
		switch {
		case p.Pos && p.Required:
			s += " <" + n + ">"
		case p.Pos:
			s += " [" + n + "]"
		}
	}
	for _, p := range o.Params {
		if p.Pos {
			continue
		}
		n := "--" + strings.ReplaceAll(p.Name, "_", "-")
		if p.Type != "bool" {
			n += " <" + p.Type + ">"
		}
		if p.Required {
			s += " " + n
		} else {
			s += " [" + n + "]"
		}
	}
	return s
}

// ParseArgs turns command line words into arguments.
func (o *Op) ParseArgs(words []string) (map[string]any, error) {
	args := map[string]any{}
	var pos []Param
	for _, p := range o.Params {
		if p.Pos {
			pos = append(pos, p)
		}
	}
	onlyPos := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "--" && !onlyPos {
			onlyPos = true
			continue
		}
		if strings.HasPrefix(w, "--") && !onlyPos {
			name, val, hasVal := strings.Cut(w[2:], "=")
			name = strings.ReplaceAll(name, "-", "_")
			p := o.param(name)
			if p == nil && strings.HasPrefix(name, "no_") {
				if q := o.param(name[3:]); q != nil && q.Type == "bool" {
					args[q.Name] = false
					continue
				}
			}
			if p == nil {
				return nil, bad("%s 没有选项 --%s。用法：%s", o.Name, strings.ReplaceAll(name, "_", "-"), o.Usage())
			}
			if p.Type == "bool" && !hasVal {
				args[p.Name] = true
				continue
			}
			if !hasVal {
				if i+1 >= len(words) {
					return nil, bad("选项 --%s 缺少值", name)
				}
				i++
				val = words[i]
			}
			if p.Type == "list" && !strings.HasPrefix(val, "[") {
				l, _ := args[p.Name].([]any)
				args[p.Name] = append(l, val)
				continue
			}
			args[p.Name] = val
			continue
		}
		if len(pos) == 0 {
			return nil, bad("%s 不需要多余的参数 %q。用法：%s", o.Name, w, o.Usage())
		}
		p := pos[0]
		if p.Rest {
			if p.Type == "list" {
				if strings.HasPrefix(w, "[") && args[p.Name] == nil {
					args[p.Name] = w
					continue
				}
				l, _ := args[p.Name].([]any)
				args[p.Name] = append(l, w)
				continue
			}
			// Everything after the first word belongs to it, including things that look like options.
			args[p.Name] = strings.Join(words[i:], " ")
			return args, nil
		}
		args[p.Name] = w
		pos = pos[1:]
	}
	return args, nil
}

// SplitWords splits a command line the way a shell does: quotes group words, a backslash escapes inside double quotes.
func SplitWords(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var quote rune
	in := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == 0 && (r == '"' || r == '\''):
			quote, in = r, true
		case quote != 0 && r == quote:
			quote = 0
		case quote == '"' && r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
			i++
			cur.WriteRune(rs[i])
		case quote == 0 && (r == ' ' || r == '\t' || r == '\n'):
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, bad("引号没有配对：%s", s)
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}

// Run executes an operation by name.
func (a *App) Run(ctx context.Context, via, name string, in map[string]any) (*Result, error) {
	o := Find(name)
	if o == nil {
		return nil, device.Errf("unknown_op", "没有功能 %q。%s", name, suggest(name))
	}
	args, err := o.Prepare(in)
	if err != nil {
		return nil, err
	}
	c := &Call{App: a, Args: args, Via: via}
	limit := o.Timeout
	if limit == 0 {
		limit = 60 * time.Second
	}
	if t := c.flt("timeout"); t > 0 {
		// The operation sees its own timeout argument; the hard limit leaves room for the work around it.
		limit = max(limit, time.Duration(t*float64(time.Second))+30*time.Second)
	}
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	c.Context = cctx
	c.confirmed = c.on("confirm")
	if !o.NoDevice {
		if c.D, err = a.Manager.Get(cctx, c.str("device"), a.Config().Device); err != nil {
			return nil, err
		}
	}
	if err := c.allow(o.Danger, o.Name); err != nil {
		return nil, err
	}
	if o.Acts && c.D != nil && via != "window" {
		c.D.ActMu.Lock()
		defer c.D.ActMu.Unlock()
	}
	// Checked after waiting for the turn: the user may have taken over in the meantime.
	if c.D != nil && c.D.Paused() && via != "window" && !whilePaused[o.Name] {
		return nil, device.Errf("paused", "用户正在亲自操作这台手机，agent 已暂停。请等用户在小灵通窗口点「交还」")
	}
	start := time.Now()
	r, err := o.Run(c)
	if err != nil && cctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		err = device.Errf("timeout", "%s 超时（%v）：%v", o.Name, limit, err)
	}
	a.audit(c, o, time.Since(start), r, err)
	return r, err
}

// whilePaused lists what an agent may still do while the user has taken over: look, but not touch.
var whilePaused = map[string]bool{"ui": true, "wait": true, "screenshot": true, "current": true, "apps": true, "app": true, "logs": true,
	"crashes": true, "info": true, "perf": true, "files": true, "pull": true, "record": true, "window": true, "handoff": true, "takeover": true}

// allow enforces confirmation of dangerous operations.
func (c *Call) allow(level int, what string) error {
	if level == Safe || c.confirmed {
		return nil
	}
	if level == Risky && c.D != nil && c.App.Trusted(c.D.ID) {
		return nil
	}
	why := "会影响手机上的数据"
	if level == Critical {
		why = "会中断所有正在使用这台手机的人和程序"
	}
	return device.Errf("needs_confirm", "%s %s。请先征得用户同意，再加 confirm=true（命令行用 --confirm）执行", what, why)
}

func suggest(name string) string {
	type hit struct {
		n string
		d int
	}
	var hits []hit
	for _, o := range table {
		if strings.Contains(o.Name, name) || strings.Contains(name, o.Name) {
			hits = append(hits, hit{o.Name, 0})
		} else if d := distance(name, o.Name); d <= 2 {
			hits = append(hits, hit{o.Name, d})
		}
	}
	if len(hits) == 0 {
		return "用 xlt help 查看全部功能"
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].d < hits[j].d })
	var names []string
	for _, h := range hits[:min(3, len(hits))] {
		names = append(names, h.n)
	}
	return "是不是想用 " + strings.Join(names, "、") + "？"
}

func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// AsError extracts the code and message shown to callers.
func AsError(err error) *device.Error {
	var e *device.Error
	if errors.As(err, &e) {
		return e
	}
	return &device.Error{Code: "failed", Msg: err.Error()}
}
