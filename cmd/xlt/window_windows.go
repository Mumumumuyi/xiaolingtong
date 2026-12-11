package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	messageBox      = user32.NewProc("MessageBoxW")
	setWindowPos    = user32.NewProc("SetWindowPos")
	getWindowRect   = user32.NewProc("GetWindowRect")
	getClientRect   = user32.NewProc("GetClientRect")
	getDpiForWindow = user32.NewProc("GetDpiForWindow")
	setForeground   = user32.NewProc("SetForegroundWindow")
	showWindow      = user32.NewProc("ShowWindow")
	isIconic        = user32.NewProc("IsIconic")
	isZoomed        = user32.NewProc("IsZoomed")
	monitorFromWin  = user32.NewProc("MonitorFromWindow")
	getMonitorInfo  = user32.NewProc("GetMonitorInfoW")
)

type rect struct{ L, T, R, B int32 }

func alert(s string) {
	t, _ := syscall.UTF16PtrFromString(s)
	c, _ := syscall.UTF16PtrFromString("小灵通")
	messageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10)
}

// spawn starts a program that outlives this one and has no console window.
func spawn(exe string, args ...string) error {
	c := exec.Command(exe, args...)
	// Not inheriting the working directory keeps that folder deletable.
	c.Dir = filepath.Dir(exe)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000 | 0x00000200} // no window, new process group
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func spawnWindow(id string) error {
	exe := filepath.Join(filepath.Dir(self()), "小灵通.exe")
	if _, err := os.Stat(exe); err != nil {
		return spawn(self(), "window-here", "--device", id)
	}
	return spawn(exe, "window", "--device", id)
}

func window(dir string, args []string) error {
	runtime.LockOSThread()
	// Per-monitor DPI awareness (v2): sizes below are real pixels, and the picture stays sharp on scaled displays.
	user32.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3))
	id := ""
	for i, a := range args {
		if a == "--device" && i+1 < len(args) {
			id = args[i+1]
		}
	}
	c, err := connect(dir)
	if err != nil {
		return err
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus:     true,
		DataPath:      filepath.Join(dir, "webview"),
		WindowOptions: webview2.WindowOptions{Title: "小灵通", Width: 460, Height: 900, IconId: 1, Center: true},
	})
	if w == nil {
		return errors.New("无法打开窗口：系统缺少 Microsoft Edge WebView2 运行时，请从微软官网安装后重试")
	}
	defer w.Destroy()
	hwnd := uintptr(w.Window())
	// fit resizes the page area to w x h CSS pixels, within the screen the window is on.
	w.Bind("xltFit", func(cw, ch float64) {
		w.Dispatch(func() {
			if z, _, _ := isZoomed.Call(hwnd); z != 0 {
				return
			}
			dpi, _, _ := getDpiForWindow.Call(hwnd)
			k := float64(dpi) / 96
			var o, in rect
			getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&o)))
			getClientRect.Call(hwnd, uintptr(unsafe.Pointer(&in)))
			nw := int32(cw*k) + (o.R - o.L) - in.R
			nh := int32(ch*k) + (o.B - o.T) - in.B
			mon, _, _ := monitorFromWin.Call(hwnd, 2)
			mi := struct {
				Size       uint32
				Full, Work rect
				Flags      uint32
			}{Size: 40}
			getMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi)))
			nw, nh = min(nw, mi.Work.R-mi.Work.L), min(nh, mi.Work.B-mi.Work.T)
			x := max(mi.Work.L, min(o.L, mi.Work.R-nw))
			y := max(mi.Work.T, min(o.T, mi.Work.B-nh))
			setWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(nw), uintptr(nh), 0x14) // keep z-order, do not activate
		})
	})
	w.Bind("xltTop", func(on bool) {
		w.Dispatch(func() {
			after := ^uintptr(1) // HWND_NOTOPMOST
			if on {
				after = ^uintptr(0) // HWND_TOPMOST
			}
			setWindowPos.Call(hwnd, after, 0, 0, 0, 0, 0x13)
		})
	})
	w.Bind("xltFocus", func() {
		w.Dispatch(func() {
			if m, _, _ := isIconic.Call(hwnd); m != 0 {
				showWindow.Call(hwnd, 9)
			}
			setForeground.Call(hwnd)
		})
	})
	w.Bind("xltTitle", func(s string) { w.Dispatch(func() { w.SetTitle(s) }) })
	w.Bind("xltReveal", func(path string) {
		exec.Command("explorer.exe", "/select,"+filepath.Clean(path)).Start()
	})
	w.Navigate(fmt.Sprintf("%s/#token=%s&device=%s", c.url, url.QueryEscape(c.token), url.QueryEscape(id)))
	w.Run()
	return nil
}
