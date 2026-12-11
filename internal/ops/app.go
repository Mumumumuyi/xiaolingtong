package ops

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"xiaolingtong/internal/device"
)

// Config is saved in the data folder.
type Config struct {
	Port    int      `json:"port"`
	Token   string   `json:"token"`
	Device  string   `json:"device,omitempty"`  // default phone
	Trusted []string `json:"trusted,omitempty"` // phones on which risky operations need no confirmation
}

// Event is sent to every open window.
type Event struct {
	Type   string `json:"type"`
	Device string `json:"device,omitempty"`
	Data   any    `json:"data,omitempty"`
}

// App is the shared state of the running service.
type App struct {
	Dir        string
	Manager    *device.Manager
	OpenWindow func(deviceID string) error

	mu       sync.Mutex
	cfg      Config
	subs     map[chan Event]bool
	handoffs map[string]string
	logMu    sync.Mutex
	recent   []Action
}

// Action is one entry of the activity log.
type Action struct {
	Time   time.Time `json:"time"`
	Device string    `json:"device,omitempty"`
	Via    string    `json:"via"`
	Op     string    `json:"op"`
	Args   string    `json:"args,omitempty"`
	OK     bool      `json:"ok"`
	Error  string    `json:"error,omitempty"`
	MS     int64     `json:"ms"`
}

// NewApp creates the state with an already loaded configuration.
func NewApp(dir string, cfg Config) *App {
	return &App{Dir: dir, cfg: cfg, subs: map[chan Event]bool{}}
}

// ConfigPath returns the settings file of a data folder.
func ConfigPath(dir string) string { return filepath.Join(dir, "config.json") }

// Config returns a copy of the settings.
func (a *App) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.cfg
	c.Trusted = append([]string(nil), c.Trusted...)
	return c
}

// SaveConfig writes settings so that only the current user's profile holds them.
func SaveConfig(dir string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := ConfigPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ConfigPath(dir))
}

// Update changes and saves the settings.
func (a *App) Update(fn func(*Config)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(&a.cfg)
	return SaveConfig(a.Dir, a.cfg)
}

// Trusted reports whether risky operations on the phone need no confirmation.
func (a *App) Trusted(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.cfg.Trusted {
		if t == id {
			return true
		}
	}
	return false
}

// Listen subscribes to events. Call the returned function to stop.
func (a *App) Listen() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	a.mu.Lock()
	a.subs[ch] = true
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		delete(a.subs, ch)
		a.mu.Unlock()
	}
}

// Emit sends an event to every listener; a listener that fell behind misses it.
func (a *App) Emit(e Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for ch := range a.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Recent returns the latest actions, oldest first.
func (a *App) Recent() []Action {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	return append([]Action(nil), a.recent...)
}

func (a *App) audit(c *Call, o *Op, took time.Duration, r *Result, err error) {
	if c.Via == "window" && !o.Acts && o.Danger == Safe {
		return // the window polls logs and lists; that is not an action
	}
	act := Action{Time: time.Now(), Via: c.Via, Op: o.Name, Args: describe(o, c.Args), OK: err == nil, MS: took.Milliseconds()}
	if c.D != nil {
		act.Device = c.D.ID
	}
	if err != nil {
		act.Error = AsError(err).Msg
	}
	a.logMu.Lock()
	a.recent = append(a.recent, act)
	if len(a.recent) > 200 {
		a.recent = append([]Action(nil), a.recent[len(a.recent)-200:]...)
	}
	if b, err := json.Marshal(act); err == nil {
		p := filepath.Join(a.Dir, "logs", "actions-"+act.Time.Format("2006-01-02")+".jsonl")
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.Write(append(b, '\n'))
			f.Close()
		} else {
			log.Printf("写操作日志失败：%v", err)
		}
	}
	a.logMu.Unlock()
	a.Emit(Event{Type: "action", Device: act.Device, Data: act})
}

// describe renders arguments for the log, leaving out typed text, which may be a password.
func describe(o *Op, args map[string]any) string {
	var keys []string
	for k := range args {
		if k != "device" && k != "confirm" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		p := o.param(k)
		v := args[k]
		if p != nil && p.Default != nil && fmt.Sprint(p.Default) == fmt.Sprint(v) {
			continue
		}
		s := fmt.Sprint(v)
		if k == o.Secret {
			s = fmt.Sprintf("（%d 个字）", len([]rune(s)))
		} else if rs := []rune(s); len(rs) > 120 {
			s = string(rs[:120]) + "…"
		}
		out = append(out, k+"="+s)
	}
	return strings.Join(out, " ")
}

// Handoff sets or clears the message asking the user to do something on the phone.
func (a *App) Handoff(id, reason string) {
	a.mu.Lock()
	if a.handoffs == nil {
		a.handoffs = map[string]string{}
	}
	if reason == "" {
		delete(a.handoffs, id)
	} else {
		a.handoffs[id] = reason
	}
	a.mu.Unlock()
	a.Emit(Event{Type: "devices"})
}

// HandoffReason returns the pending request to the user, if any.
func (a *App) HandoffReason(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.handoffs[id]
}
