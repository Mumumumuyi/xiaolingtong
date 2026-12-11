// Package adb talks to the local adb server over its socket protocol. It never spawns adb.exe except to
// start the server when none is running, because every process launch costs far more than the request itself.
package adb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const serverAddr = "127.0.0.1:5037"

// ServerError is a refusal sent by the adb server or the phone.
type ServerError struct{ Msg string }

func (e *ServerError) Error() string { return e.Msg }

// Device is one line of "adb devices -l". A phone connected twice (USB and Wi-Fi) appears twice.
type Device struct {
	Serial      string
	State       string
	TransportID string
	Model       string
}

// Link tells how the transport reaches the phone.
func (d Device) Link() string {
	switch {
	case strings.HasPrefix(d.Serial, "emulator-"):
		return "emulator"
	case strings.Contains(d.Serial, "._adb-tls"), strings.Contains(d.Serial, "._adb."):
		return "wifi"
	case strings.Contains(d.Serial, ":"):
		return "wifi"
	}
	return "usb"
}

var startMu sync.Mutex

func dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", serverAddr)
	if err == nil {
		return c, nil
	}
	startMu.Lock()
	defer startMu.Unlock()
	if c, err = d.DialContext(ctx, "tcp", serverAddr); err == nil {
		return c, nil
	}
	if err := startServer(ctx); err != nil {
		return nil, err
	}
	return d.DialContext(ctx, "tcp", serverAddr)
}

// Find locates adb: XLT_ADB, next to this program, PATH, then the usual Android SDK folders.
func Find() (string, error) {
	name := "adb"
	if runtime.GOOS == "windows" {
		name = "adb.exe"
	}
	var list []string
	if p := os.Getenv("XLT_ADB"); p != "" {
		list = append(list, p)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		list = append(list, filepath.Join(dir, name), filepath.Join(dir, "platform-tools", name))
	}
	if p, err := exec.LookPath(name); err == nil {
		list = append(list, p)
	}
	for _, root := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Android", "Sdk")} {
		if root != "" {
			list = append(list, filepath.Join(root, "platform-tools", name))
		}
	}
	for _, p := range list {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("找不到 adb。请安装 Android platform-tools（winget install Google.PlatformTools），或把 adb.exe 放到小灵通同一个文件夹")
}

func startServer(ctx context.Context) error {
	p, err := Find()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, p, "start-server")
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("启动 adb 服务失败：%v %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func send(c net.Conn, msg string) error {
	if _, err := fmt.Fprintf(c, "%04x%s", len(msg), msg); err != nil {
		return err
	}
	return status(c)
}

func status(c io.Reader) error {
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil {
		return fmt.Errorf("adb 连接中断：%w", err)
	}
	switch string(b) {
	case "OKAY":
		return nil
	case "FAIL":
		s, err := block(c)
		if err != nil {
			return err
		}
		return &ServerError{s}
	}
	return fmt.Errorf("adb 返回了无法识别的状态 %q", b)
}

func block(c io.Reader) (string, error) {
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(string(b), 16, 32)
	if err != nil {
		return "", err
	}
	b = make([]byte, n)
	_, err = io.ReadFull(c, b)
	return string(b), err
}

// bind closes c when ctx ends, so blocked reads return. Call the returned function when done.
func bind(ctx context.Context, c net.Conn) func() bool {
	return context.AfterFunc(ctx, func() { c.Close() })
}

// Host runs a "host:" query that answers with one length-prefixed block.
func Host(ctx context.Context, query string) (string, error) {
	c, err := dial(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	defer bind(ctx, c)()
	if err := send(c, query); err != nil {
		return "", err
	}
	return block(c)
}

// Devices lists the current transports.
func Devices(ctx context.Context) ([]Device, error) {
	s, err := Host(ctx, "host:devices-l")
	if err != nil {
		return nil, err
	}
	return parseDevices(s), nil
}

func parseDevices(s string) []Device {
	var out []Device
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		d := Device{Serial: f[0], State: f[1]}
		for _, kv := range f[2:] {
			k, v, _ := strings.Cut(kv, ":")
			switch k {
			case "transport_id":
				d.TransportID = v
			case "model":
				d.Model = v
			}
		}
		out = append(out, d)
	}
	return out
}

// Track calls fn with the device list now and after every change, until ctx ends or the server goes away.
func Track(ctx context.Context, fn func([]Device)) error {
	c, err := dial(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer bind(ctx, c)()
	if err := send(c, "host:track-devices-l"); err != nil {
		return err
	}
	for {
		s, err := block(c)
		if err != nil {
			return err
		}
		fn(parseDevices(s))
	}
}

// Open connects to a service on the phone, for example "localabstract:name" or "exec:cmd".
func Open(ctx context.Context, transport, service string) (net.Conn, error) {
	c, err := dial(ctx)
	if err != nil {
		return nil, err
	}
	stop := bind(ctx, c)
	for _, m := range []string{"host:transport-id:" + transport, service} {
		if err := send(c, m); err != nil {
			stop()
			c.Close()
			return nil, err
		}
	}
	if !stop() {
		return nil, ctx.Err()
	}
	return c, nil
}

// Result of a shell command.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Shell runs a command and returns its output and exit code.
func Shell(ctx context.Context, transport, command string) (Result, error) {
	var r Result
	c, err := Open(ctx, transport, "shell,v2,raw:"+command)
	if err != nil {
		return r, err
	}
	defer c.Close()
	defer bind(ctx, c)()
	// Tell the phone that no input will follow, otherwise commands reading stdin would hang.
	if _, err := c.Write([]byte{3, 0, 0, 0, 0}); err != nil {
		return r, err
	}
	var stdout, stderr bytes.Buffer
	h := make([]byte, 5)
	for {
		if _, err := io.ReadFull(c, h); err != nil {
			r.Stdout, r.Stderr = stdout.String(), stderr.String()
			if ctx.Err() != nil {
				return r, ctx.Err()
			}
			return r, fmt.Errorf("命令执行中断：%w", err)
		}
		n := int64(binary.LittleEndian.Uint32(h[1:]))
		switch h[0] {
		case 1:
			_, err = io.CopyN(&stdout, c, n)
		case 2:
			_, err = io.CopyN(&stderr, c, n)
		case 3:
			b := make([]byte, n)
			if _, err = io.ReadFull(c, b); err == nil && n > 0 {
				r.Stdout, r.Stderr, r.ExitCode = stdout.String(), stderr.String(), int(b[0])
				return r, nil
			}
		default:
			_, err = io.CopyN(io.Discard, c, n)
		}
		if err != nil {
			return r, err
		}
	}
}

// Feed runs a command, streams in to it and returns everything it printed.
func Feed(ctx context.Context, transport, command string, in io.Reader) (string, error) {
	c, err := Open(ctx, transport, "exec:"+command)
	if err != nil {
		return "", err
	}
	defer c.Close()
	defer bind(ctx, c)()
	_, werr := io.Copy(c, in)
	// Even when the phone stops reading early it explains why on its output.
	out, rerr := io.ReadAll(c)
	if len(out) > 0 {
		return string(out), nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", errors.Join(werr, rerr)
}

// Push copies r to a file on the phone.
func Push(ctx context.Context, transport, remote string, mode os.FileMode, mtime time.Time, r io.Reader) error {
	c, err := Open(ctx, transport, "sync:")
	if err != nil {
		return err
	}
	defer c.Close()
	defer bind(ctx, c)()
	if err := syncReq(c, "SEND", fmt.Sprintf("%s,%d", remote, 0o100000|uint32(mode.Perm()))); err != nil {
		return err
	}
	buf := make([]byte, 8+64*1024)
	copy(buf, "DATA")
	for {
		n, err := io.ReadFull(r, buf[8:])
		if n > 0 {
			binary.LittleEndian.PutUint32(buf[4:], uint32(n))
			if _, werr := c.Write(buf[:8+n]); werr != nil {
				break // the phone closed early; its FAIL message is read below
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return err
		}
	}
	done := append([]byte("DONE"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(done[4:], uint32(mtime.Unix()))
	c.Write(done)
	id, n, err := syncHead(c)
	if err != nil {
		return err
	}
	if id == "OKAY" {
		return nil
	}
	return syncFail(c, n)
}

// Pull copies a file from the phone to w.
func Pull(ctx context.Context, transport, remote string, w io.Writer) (int64, error) {
	c, err := Open(ctx, transport, "sync:")
	if err != nil {
		return 0, err
	}
	defer c.Close()
	defer bind(ctx, c)()
	if err := syncReq(c, "RECV", remote); err != nil {
		return 0, err
	}
	var total int64
	for {
		id, n, err := syncHead(c)
		if err != nil {
			return total, err
		}
		switch id {
		case "DATA":
			m, err := io.CopyN(w, c, int64(n))
			total += m
			if err != nil {
				return total, err
			}
		case "DONE":
			return total, nil
		default:
			return total, syncFail(c, n)
		}
	}
}

func syncReq(c io.Writer, id, arg string) error {
	b := make([]byte, 8, 8+len(arg))
	copy(b, id)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(arg)))
	_, err := c.Write(append(b, arg...))
	return err
}

func syncHead(c io.Reader) (string, uint32, error) {
	b := make([]byte, 8)
	if _, err := io.ReadFull(c, b); err != nil {
		return "", 0, err
	}
	return string(b[:4]), binary.LittleEndian.Uint32(b[4:]), nil
}

func syncFail(c io.Reader, n uint32) error {
	b := make([]byte, min(n, 4096))
	io.ReadFull(c, b)
	return &ServerError{string(b)}
}

// Forward exposes a phone service on a local TCP port. Port 0 picks a free one. It returns the port used.
// It fails when the port is already forwarded, possibly by another program.
func Forward(ctx context.Context, transport, local, remote string) (string, error) {
	c, err := dial(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	defer bind(ctx, c)()
	if err := send(c, "host-transport-id:"+transport+":forward:norebind:"+local+";"+remote); err != nil {
		return "", err
	}
	if err := status(c); err != nil {
		return "", err
	}
	if local == "tcp:0" {
		return block(c)
	}
	return strings.TrimPrefix(local, "tcp:"), nil
}

// RemoveForward removes one local port forward.
func RemoveForward(ctx context.Context, transport, local string) error {
	c, err := dial(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer bind(ctx, c)()
	if err := send(c, "host-transport-id:"+transport+":killforward:"+local); err != nil {
		return err
	}
	return status(c)
}

// Reverse exposes a computer port inside the phone. Without replace it fails when the port is already in use.
func Reverse(ctx context.Context, transport, remote, local string, replace bool) error {
	rule := "norebind:"
	if replace {
		rule = ""
	}
	return reverse(ctx, transport, "reverse:forward:"+rule+remote+";"+local)
}

// RemoveReverse removes one reverse forward.
func RemoveReverse(ctx context.Context, transport, remote string) error {
	return reverse(ctx, transport, "reverse:killforward:"+remote)
}

func reverse(ctx context.Context, transport, service string) error {
	c, err := Open(ctx, transport, service)
	if err != nil {
		return err
	}
	defer c.Close()
	defer bind(ctx, c)()
	return status(c)
}

// Reverses lists reverse forwards as "host-N remote local" lines.
func Reverses(ctx context.Context, transport string) (string, error) {
	c, err := Open(ctx, transport, "reverse:list-forward")
	if err != nil {
		return "", err
	}
	defer c.Close()
	defer bind(ctx, c)()
	return block(c)
}

// Quote makes s a single word for the phone's shell.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
