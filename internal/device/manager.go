// Package device turns adb transports into phones and keeps the phone-side programs running.
package device

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"xiaolingtong/internal/adb"
)

// Error is an expected failure with a stable code that agents can act on.
type Error struct {
	Code string
	Msg  string
	Data any
}

func (e *Error) Error() string { return e.Msg }

// Errf builds an Error.
func Errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// Manager tracks connected phones. One phone reachable over USB and Wi-Fi is a single Device.
type Manager struct {
	ctx      context.Context
	owner    string // marks our programs on the phone, the same after a restart
	OnChange func() // called after the device list or a device state changed
	mu       sync.Mutex
	devices  map[string]*Device // by hardware serial
	problems []adb.Device       // transports that are not usable (unauthorized, offline)
	ready    chan struct{}      // closed once the first device list was processed
	trackErr error
}

// NewManager starts tracking devices until ctx ends.
func NewManager(ctx context.Context, owner string, onChange func()) *Manager {
	m := &Manager{ctx: ctx, owner: owner, OnChange: onChange, devices: map[string]*Device{}, ready: make(chan struct{})}
	go m.track()
	return m
}

func (m *Manager) track() {
	var once sync.Once
	updates := make(chan []adb.Device, 64)
	defer close(updates)
	go func() {
		for list := range updates {
			// Only the newest list matters.
			for len(updates) > 0 {
				if l, ok := <-updates; ok {
					list = l
				}
			}
			m.update(list)
			once.Do(func() { close(m.ready) })
		}
	}()
	for m.ctx.Err() == nil {
		err := adb.Track(m.ctx, func(l []adb.Device) { updates <- l })
		m.mu.Lock()
		m.trackErr = err
		m.mu.Unlock()
		updates <- nil
		select {
		case <-m.ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (m *Manager) update(list []adb.Device) {
	known := map[string]string{} // transport id -> hardware serial
	m.mu.Lock()
	for id, d := range m.devices {
		for _, t := range d.transports() {
			known[t.TransportID] = id
		}
	}
	m.mu.Unlock()

	byID := map[string][]adb.Device{}
	props := map[string]map[string]string{}
	var problems []adb.Device
	for _, t := range list {
		if t.State != "device" {
			problems = append(problems, t)
			continue
		}
		id := known[t.TransportID]
		if id == "" {
			p, err := readProps(m.ctx, t.TransportID)
			if err != nil {
				t.State = "unresponsive"
				problems = append(problems, t)
				continue
			}
			if id = p["ro.serialno"]; id == "" {
				id = t.Serial
			}
			props[id] = p
		}
		byID[id] = append(byID[id], t)
	}

	m.mu.Lock()
	m.problems = problems
	if len(list) > 0 {
		m.trackErr = nil
	}
	for id, ts := range byID {
		d := m.devices[id]
		if d == nil {
			d = newDevice(m.ctx, m.owner, id, props[id], m.changed)
			m.devices[id] = d
		}
		// USB first: it is faster and does not depend on the network.
		sort.SliceStable(ts, func(i, j int) bool { return rank(ts[i]) < rank(ts[j]) })
		d.setTransports(ts)
	}
	for id, d := range m.devices {
		if byID[id] == nil {
			d.setTransports(nil)
		}
	}
	m.mu.Unlock()
	m.changed()
}

func (m *Manager) changed() {
	if m.OnChange != nil {
		m.OnChange()
	}
}

func rank(d adb.Device) int {
	switch {
	case d.Link() == "usb":
		return 0
	case d.Link() == "emulator":
		return 1
	case strings.Contains(d.Serial, "_adb-tls"):
		return 2
	}
	return 3
}

func readProps(ctx context.Context, transport string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	names := []string{"ro.serialno", "ro.product.marketname", "ro.product.manufacturer", "ro.product.model",
		"ro.build.version.release", "ro.build.version.sdk"}
	cmd := ""
	for _, n := range names {
		cmd += "getprop " + n + ";"
	}
	r, err := adb.Shell(ctx, transport, cmd)
	if err != nil {
		return nil, err
	}
	p := map[string]string{}
	lines := strings.Split(r.Stdout, "\n")
	for i, n := range names {
		if i < len(lines) {
			p[n] = strings.TrimSpace(lines[i])
		}
	}
	return p, nil
}

// wait blocks until the first device list arrived, so a freshly started daemon does not report "no device".
func (m *Manager) wait(ctx context.Context) {
	select {
	case <-m.ready:
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
}

// List returns every phone seen in this session, connected ones first.
func (m *Manager) List(ctx context.Context) []*Device {
	m.wait(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Device, 0, len(m.devices))
	for _, d := range m.devices {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i].Online(), out[j].Online(); a != b {
			return a
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Problems lists transports that cannot be used yet, with a hint on what to do.
func (m *Manager) Problems() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	if m.trackErr != nil {
		out = append(out, m.trackErr.Error())
	}
	for _, p := range m.problems {
		hint := "状态 " + p.State
		switch p.State {
		case "unauthorized":
			hint = "未授权：请在手机上点「允许 USB 调试」"
		case "offline":
			hint = "离线：重新插拔数据线，或重新连接 Wi-Fi 调试"
		}
		out = append(out, p.Serial+" "+hint)
	}
	return out
}

// Get finds a phone by hardware serial, adb serial or part of its name. An empty query means the only phone,
// or preferred when several are connected.
func (m *Manager) Get(ctx context.Context, query, preferred string) (*Device, error) {
	var online []*Device
	for _, d := range m.List(ctx) {
		if d.Online() {
			online = append(online, d)
		}
	}
	if query == "" && len(online) != 1 {
		query = preferred
	}
	if query == "" {
		if len(online) == 1 {
			return online[0], nil
		}
		if len(online) == 0 {
			msg := "没有连接手机。请插上数据线并打开 USB 调试，或用 pair / connect 走局域网连接"
			if p := m.Problems(); len(p) > 0 {
				msg += "。" + strings.Join(p, "；")
			}
			return nil, Errf("no_device", "%s", msg)
		}
		return nil, Errf("many_devices", "连接了多台手机，请用 --device 指定：%s", names(online))
	}
	var match []*Device
	for _, d := range online {
		if d.ID == query || d.HasSerial(query) {
			return d, nil
		}
		if strings.Contains(strings.ToLower(d.Name), strings.ToLower(query)) {
			match = append(match, d)
		}
	}
	if len(match) == 1 {
		return match[0], nil
	}
	return nil, Errf("no_device", "找不到手机 %q，当前在线：%s", query, names(online))
}

func names(ds []*Device) string {
	if len(ds) == 0 {
		return "无"
	}
	var s []string
	for _, d := range ds {
		s = append(s, d.ID+"（"+d.Name+"）")
	}
	return strings.Join(s, "、")
}
