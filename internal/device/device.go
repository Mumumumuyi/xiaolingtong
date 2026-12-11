package device

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"xiaolingtong/internal/adb"
)

//go:embed assets/helper.jar
var helperJar []byte

//go:embed assets/scrcpy-server
var scrcpyServer []byte

// The shell user normally owns /data/local/tmp; some phones have it mislabeled, so its own data folder is the fallback.
const pickDir = `for d in /data/local/tmp /data/user_de/0/com.android.shell/files /data/data/com.android.shell/files; do ` +
	`t=$d/.xlt$$; (: > $t) 2>/dev/null && rm -f $t && echo $d && break; done`

// Device is one phone, however many ways it is connected.
type Device struct {
	ID      string
	Name    string
	Android string
	SDK     string

	ctx     context.Context
	owner   string
	changed func()

	mu     sync.Mutex
	trans  []adb.Device
	helper *helper
	dir    string // writable folder on the phone

	startMu sync.Mutex // serializes helper starts

	blackoutMu sync.Mutex // serializes switching, so that a restore never overtakes the user
	blackout   bool       // the user wants the panel off; survives helper restarts
	lockTouch  bool
	watching   bool
	paused     bool       // a human took over
	inputMu    sync.Mutex // held while an agent's input is sent

	sessMu  sync.Mutex
	session *Session

	Refs RefTable
	size atomic.Uint64 // last known screen size, width << 32 | height
	// ActMu serializes agent actions, so that two agents cannot interleave gestures on one phone.
	ActMu sync.Mutex
}

func newDevice(ctx context.Context, owner, id string, p map[string]string, changed func()) *Device {
	name := p["ro.product.marketname"]
	if name == "" {
		name = strings.TrimSpace(p["ro.product.manufacturer"] + " " + p["ro.product.model"])
	}
	return &Device{ID: id, Name: name, Android: p["ro.build.version.release"], SDK: p["ro.build.version.sdk"], ctx: ctx, owner: owner, changed: changed}
}

func (d *Device) transports() []adb.Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]adb.Device(nil), d.trans...)
}

func (d *Device) setTransports(ts []adb.Device) {
	d.mu.Lock()
	d.trans = ts
	h := d.helper
	if h != nil {
		alive := false
		for _, t := range ts {
			alive = alive || t.TransportID == h.transport
		}
		if !alive {
			d.helper = nil
		} else {
			h = nil
		}
	}
	d.mu.Unlock()
	if h != nil {
		h.close()
	}
}

// Online reports whether the phone is reachable now.
func (d *Device) Online() bool { return len(d.transports()) > 0 }

// Links returns the connection kinds, best first, with their adb serials.
func (d *Device) Links() []string {
	out := []string{} // never null in JSON
	for _, t := range d.transports() {
		out = append(out, t.Link()+":"+t.Serial)
	}
	return out
}

// HasSerial reports whether s is one of the adb serials of this phone.
func (d *Device) HasSerial(s string) bool {
	for _, t := range d.transports() {
		if t.Serial == s {
			return true
		}
	}
	return false
}

// Transport returns the best adb transport id.
func (d *Device) Transport() (string, error) {
	if ts := d.transports(); len(ts) > 0 {
		return ts[0].TransportID, nil
	}
	return "", Errf("offline", "手机 %s 已断开", d.Name)
}

// Shell runs a command on the phone.
func (d *Device) Shell(ctx context.Context, cmd string) (adb.Result, error) {
	t, err := d.Transport()
	if err != nil {
		return adb.Result{}, err
	}
	return adb.Shell(ctx, t, cmd)
}

// Sh runs a command and returns its trimmed standard output; a non-zero exit code is an error.
func (d *Device) Sh(ctx context.Context, cmd string) (string, error) {
	r, err := d.Shell(ctx, cmd)
	if err != nil {
		return "", err
	}
	if r.ExitCode != 0 {
		msg := strings.TrimSpace(r.Stderr + "\n" + r.Stdout)
		return "", Errf("command_failed", "手机命令失败（退出码 %d）：%s", r.ExitCode, msg)
	}
	return strings.TrimSpace(r.Stdout), nil
}

// upload puts a program in the phone's writable folder and returns its path.
func (d *Device) upload(ctx context.Context, transport, name string, data []byte) (string, error) {
	d.mu.Lock()
	dir := d.dir
	d.mu.Unlock()
	if dir == "" {
		r, err := adb.Shell(ctx, transport, pickDir)
		if err != nil {
			return "", err
		}
		if dir = strings.TrimSpace(r.Stdout); dir == "" {
			return "", Errf("no_writable_dir", "手机上找不到调试用户可写的目录")
		}
		d.mu.Lock()
		d.dir = dir
		d.mu.Unlock()
	}
	path := dir + "/" + name
	return path, adb.Push(ctx, transport, path, 0o644, time.Now(), bytes.NewReader(data))
}

// helper is a running phone-side program and its pooled connections.
type helper struct {
	transport string
	name      string
	proc      net.Conn // the shell stream that keeps the process alive
	mu        sync.Mutex
	idle      []net.Conn
	closed    bool
	log       tail
}

func (h *helper) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, c := range h.idle {
		c.Close()
	}
	h.idle = nil
	h.proc.Close()
}

func (h *helper) dead() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func (h *helper) conn(ctx context.Context) (net.Conn, error) {
	h.mu.Lock()
	if n := len(h.idle); n > 0 {
		c := h.idle[n-1]
		h.idle = h.idle[:n-1]
		h.mu.Unlock()
		return c, nil
	}
	h.mu.Unlock()
	return adb.Open(ctx, h.transport, "localabstract:"+h.name)
}

func (h *helper) release(c net.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.idle) >= 4 {
		c.Close()
		return
	}
	h.idle = append(h.idle, c)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// replaceOld ends a helper of ours that lost its connection, and waits until its screen-off mode is undone:
// otherwise it could light the screen after its successor switched it off. The quotes and brackets keep the
// command from matching itself.
func replaceOld(owner string) string {
	// The guard process, which lights the screen, has "--guard" in between: it must not be killed, only waited for.
	return `pkill -f "Main xl[t]_` + owner + `_"; i=0; while pgrep -f "xl[t]_` + owner + `_" >/dev/null && [ $i -lt 60 ]; do sleep 0.05; i=$((i+1)); done; `
}

func (d *Device) getHelper(ctx context.Context) (*helper, error) {
	d.mu.Lock()
	h := d.helper
	d.mu.Unlock()
	if h != nil && !h.dead() {
		return h, nil
	}
	d.startMu.Lock()
	defer d.startMu.Unlock()
	d.mu.Lock()
	h = d.helper
	d.mu.Unlock()
	if h != nil && !h.dead() {
		return h, nil
	}
	t, err := d.Transport()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sum := sha256.Sum256(helperJar)
	jar, err := d.upload(ctx, t, "xlt-helper-"+hex.EncodeToString(sum[:4])+".jar", helperJar)
	if err != nil {
		return nil, err
	}
	// Remove helpers of earlier versions.
	adb.Shell(ctx, t, "for f in "+jar[:strings.LastIndex(jar, "/")]+"/xlt-helper-*.jar; do [ $f = "+jar+" ] || rm -f $f; done")
	serial := randomHex(4)
	h = &helper{transport: t, name: "xlt_" + d.owner + "_" + serial}
	// The process outlives ctx: it belongs to the device, not to the request that happened to start it.
	// adbd sends SIGHUP when this program dies, which is ignored because the helper must live on to turn the screen back on.
	h.proc, err = adb.Open(d.ctx, t, "exec:"+replaceOld(d.owner)+"trap '' HUP; CLASSPATH="+jar+" exec app_process / com.xlt.Main xl''t_"+d.owner+"_"+serial+" 2>&1")
	if err != nil {
		return nil, err
	}
	go func() {
		io.Copy(&h.log, h.proc)
		h.close()
	}()
	for {
		c, err := adb.Open(ctx, t, "localabstract:"+h.name)
		if err == nil {
			h.release(c)
			break
		}
		if h.dead() || ctx.Err() != nil {
			h.close()
			return nil, Errf("helper_start_failed", "手机端助手启动失败：%v\n%s", err, h.log.String())
		}
		time.Sleep(40 * time.Millisecond)
	}
	d.mu.Lock()
	d.helper = h
	d.mu.Unlock()
	return h, nil
}

// Call runs one operation in the phone-side helper. The binary payload, if any, is returned as bytes.
func (d *Device) Call(ctx context.Context, op string, args map[string]any, out any) ([]byte, error) {
	readOnly := op == "ui" || op == "shot" || op == "state" || op == "clip_get" || op == "apps"
	for attempt := 0; ; attempt++ {
		h, err := d.getHelper(ctx)
		if err != nil {
			return nil, err
		}
		b, err := h.call(ctx, op, args, out)
		var known *Error
		if err == nil || errors.As(err, &known) || ctx.Err() != nil {
			return b, err
		}
		// The link broke. Repeating is only safe when the operation does not act on the phone.
		h.close()
		if !readOnly || attempt > 0 {
			return nil, Errf("link_lost", "与手机的连接中断，操作 %s 可能已执行也可能没有，请先查看界面再决定是否重试：%v", op, err)
		}
	}
}

func (h *helper) call(ctx context.Context, op string, args map[string]any, out any) ([]byte, error) {
	c, err := h.conn(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	req := map[string]any{"op": op}
	for k, v := range args {
		req[k] = v
	}
	js, err := json.Marshal(req)
	if err != nil {
		c.Close()
		return nil, err
	}
	msg := binary.BigEndian.AppendUint32(nil, uint32(len(js)))
	if _, err = c.Write(append(msg, js...)); err != nil {
		c.Close()
		return nil, err
	}
	js, err = frame(c)
	var bin []byte
	if err == nil {
		bin, err = frame(c)
	}
	if !stop() || err != nil {
		c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	h.release(c)
	var st struct {
		OK    bool
		Code  string
		Error string
	}
	if err := json.Unmarshal(js, &st); err != nil {
		return nil, err
	}
	if !st.OK {
		return nil, &Error{Code: st.Code, Msg: st.Error}
	}
	if out != nil {
		return bin, json.Unmarshal(js, out)
	}
	return bin, nil
}

func frame(c io.Reader) ([]byte, error) {
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(b)
	if n > 64<<20 {
		return nil, fmt.Errorf("frame of %d bytes", n)
	}
	b = make([]byte, n)
	_, err := io.ReadFull(c, b)
	return b, err
}

// State of the phone as seen by the helper.
type State struct {
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Rotation      int    `json:"rotation"`
	Interactive   bool   `json:"interactive"`
	Locked        bool   `json:"locked"`
	HasPassword   bool   `json:"has_password"`
	ScreenOffMode bool   `json:"screen_off_mode"`
	TouchLocked   bool   `json:"touch_locked"`
	LastExit      string `json:"last_exit"`
}

// State queries the phone.
func (d *Device) State(ctx context.Context) (State, error) {
	var s State
	_, err := d.Call(ctx, "state", nil, &s)
	if err == nil {
		d.SetSize(s.Width, s.Height)
	}
	return s, err
}

// SetSize remembers the screen size in the current orientation.
func (d *Device) SetSize(w, h int) { d.size.Store(uint64(w)<<32 | uint64(h)) }

// Size returns the last known screen size.
func (d *Device) Size() (w, h int) {
	v := d.size.Load()
	return int(v >> 32), int(v & 0xffffffff)
}

// Blackout reports whether screen-off mode is wanted.
func (d *Device) Blackout() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.blackout
}

// SetBlackout turns the panel off while the phone keeps working, or back on.
func (d *Device) SetBlackout(ctx context.Context, on, lockTouch bool) (touchLocked bool, err error) {
	d.blackoutMu.Lock()
	defer d.blackoutMu.Unlock()
	if !on {
		d.mu.Lock()
		d.blackout = false
		d.mu.Unlock()
		defer d.changed()
		_, err = d.Call(ctx, "screen_on", nil, nil)
		return false, err
	}
	var r struct {
		TouchLocked bool `json:"touch_locked"`
	}
	if _, err = d.Call(ctx, "screen_off", map[string]any{"lock_touch": lockTouch}, &r); err != nil {
		return false, err
	}
	d.mu.Lock()
	d.blackout, d.lockTouch = true, lockTouch
	watch := !d.watching
	d.watching = true
	d.mu.Unlock()
	if watch {
		go d.watchBlackout()
	}
	d.changed()
	return r.TouchLocked, nil
}

// watchBlackout notices when the user leaves screen-off mode with the power button, and restores the mode
// after the phone-side helper was restarted (for example when the cable was pulled and Wi-Fi took over).
func (d *Device) watchBlackout() {
	for {
		time.Sleep(time.Second)
		d.mu.Lock()
		if !d.blackout || d.ctx.Err() != nil {
			d.watching = false
			d.mu.Unlock()
			return
		}
		online, lock := len(d.trans) > 0, d.lockTouch
		d.mu.Unlock()
		if !online {
			continue
		}
		ctx, cancel := context.WithTimeout(d.ctx, 10*time.Second)
		s, err := d.State(ctx)
		if err == nil && !s.ScreenOffMode {
			if s.LastExit == "power_button" {
				d.mu.Lock()
				d.blackout = false
				d.mu.Unlock()
				d.changed()
			} else {
				d.blackoutMu.Lock()
				if d.Blackout() { // unless the user switched it off in the meantime
					if _, err := d.Call(ctx, "screen_off", map[string]any{"lock_touch": lock}, nil); err != nil {
						log.Printf("恢复熄屏失败：%v", err)
					}
				}
				d.blackoutMu.Unlock()
			}
		}
		cancel()
	}
}

// Paused reports whether a human took over.
func (d *Device) Paused() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.paused
}

// SetPaused blocks or allows agent actions. When it returns, no agent input is under way any more.
func (d *Device) SetPaused(p bool) {
	d.mu.Lock()
	d.paused = p
	d.mu.Unlock()
	if p {
		d.inputMu.Lock()
		d.inputMu.Unlock() //nolint:staticcheck // waiting is the point
	}
	d.changed()
}

// Input sends one input operation of an agent, unless the user has taken over.
func (d *Device) Input(ctx context.Context, op string, args map[string]any, out any) error {
	d.inputMu.Lock()
	defer d.inputMu.Unlock()
	if d.Paused() {
		return Errf("paused", "用户正在亲自操作这台手机，agent 已暂停。请等用户在小灵通窗口点「交还」")
	}
	_, err := d.Call(ctx, op, args, out)
	return err
}

// Close stops everything running on the phone.
func (d *Device) Close() {
	d.mu.Lock()
	h := d.helper
	d.helper = nil
	d.mu.Unlock()
	if h != nil {
		h.close()
	}
}

// tail keeps the last few KB written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = append([]byte(nil), t.b[len(t.b)-4096:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
