// Package daemon serves the operations over HTTP, WebSocket and MCP on 127.0.0.1.
package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"xiaolingtong/internal/device"
	"xiaolingtong/internal/ops"
	"xiaolingtong/web"
)

// DefaultPort was picked at random for this project; another free one is chosen when it is taken.
const DefaultPort = 41241

// Version of the program, also used to replace an older running service.
var Version = "1.0.0"

// Server is the running service.
type Server struct {
	App     *ops.App
	stop    context.CancelFunc
	windows atomic.Int32 // open mirror windows
}

// LoadConfig reads the settings, creating them on first use.
func LoadConfig(dir string) (ops.Config, error) {
	var c ops.Config
	b, err := os.ReadFile(ops.ConfigPath(dir))
	if err == nil {
		if err = json.Unmarshal(b, &c); err != nil {
			return c, fmt.Errorf("配置文件 %s 损坏：%w", ops.ConfigPath(dir), err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return c, err
	}
	if c.Port == 0 {
		c.Port = DefaultPort
	}
	if c.Token == "" {
		k := make([]byte, 24)
		rand.Read(k)
		c.Token = hex.EncodeToString(k)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return c, err
		}
		return c, ops.SaveConfig(dir, c)
	}
	return c, nil
}

// Run serves until ctx ends or a client asks to quit.
func Run(ctx context.Context, dir string, openWindow func(string) error) error {
	cfg, err := LoadConfig(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o700); err != nil {
		return err
	}
	ln, err := listen(&cfg)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	app := ops.NewApp(dir, cfg)
	if err := app.Update(func(c *ops.Config) { c.Port = cfg.Port }); err != nil {
		return err
	}
	app.Manager = device.NewManager(ctx, owner(cfg.Token), func() { app.Emit(ops.Event{Type: "devices"}) })
	s := &Server{App: app, stop: stop}
	app.OpenWindow = func(id string) error {
		if s.windows.Load() > 0 {
			app.Emit(ops.Event{Type: "focus", Device: id})
			return nil
		}
		return openWindow(id)
	}
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		// Give the phone its screen back before leaving.
		c, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		for _, d := range app.Manager.List(c) {
			if d.Blackout() && d.Online() {
				d.SetBlackout(c, false, false)
			}
			d.Close()
		}
		srv.Shutdown(c)
	}()
	log.Printf("小灵通 %s 监听 127.0.0.1:%d", Version, cfg.Port)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	return nil
}

// owner names this user's helper programs on the phone without revealing the token.
func owner(token string) string {
	h := sha256.Sum256([]byte("helper" + token))
	return hex.EncodeToString(h[:4])
}

func listen(cfg *ops.Config) (net.Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(cfg.Port))
	for i := 0; err != nil && i < 50; i++ {
		b := make([]byte, 2)
		rand.Read(b)
		cfg.Port = 20000 + (int(b[0])<<8|int(b[1]))%29000
		ln, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(cfg.Port))
	}
	return ln, err
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"ok": true, "version": Version, "pid": os.Getpid()})
	})
	mux.HandleFunc("POST /api/v1/quit", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"ok": true})
		s.stop()
	})
	mux.HandleFunc("GET /api/v1/ops", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, ops.Spec()) })
	mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, ops.OpenAPI(Version)) })
	mux.HandleFunc("GET /api/v1/manual", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		io.WriteString(w, ops.Manual())
	})
	mux.HandleFunc("POST /api/v1/op/{name}", s.op)
	mux.HandleFunc("POST /api/v1/upload", s.upload)
	mux.HandleFunc("/mcp", s.mcp)
	mux.HandleFunc("GET /ws", s.socket)
	mux.Handle("/", http.FileServerFS(web.FS))
	return s.guard(mux)
}

// guard admits only local pages and holders of the token. The host check defeats DNS rebinding.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.App.Config()
		p := strconv.Itoa(cfg.Port)
		if r.Host != "127.0.0.1:"+p && r.Host != "localhost:"+p {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" || r.URL.Path == "/ws" {
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if r.URL.Path == "/ws" { // browsers cannot set headers on a WebSocket
				tok = r.URL.Query().Get("token")
			}
			if subtle.ConstantTimeCompare([]byte(tok), []byte(cfg.Token)) != 1 {
				reply(w, http.StatusUnauthorized, map[string]any{"ok": false, "code": "unauthorized", "error": "缺少或错误的访问令牌"})
				return
			}
		} else {
			h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' ws://"+r.Host+"; img-src 'self' blob: data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

// op runs POST /api/v1/op/{name} with a JSON object of arguments.
func (s *Server) op(w http.ResponseWriter, r *http.Request) {
	args := map[string]any{}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err == nil && len(b) > 0 {
		err = json.Unmarshal(b, &args)
	}
	if err != nil {
		reply(w, 400, map[string]any{"ok": false, "code": "bad_json", "error": "请求内容不是 JSON 对象：" + err.Error()})
		return
	}
	via := "http"
	switch r.Header.Get("X-Xlt-Client") {
	case "cli":
		via = "cli"
	case "window":
		via = "window"
	}
	res, err := s.App.Run(r.Context(), via, r.PathValue("name"), args)
	if err != nil {
		e := ops.AsError(err)
		out := map[string]any{"ok": false, "code": e.Code, "error": e.Msg}
		if e.Data != nil {
			out["data"] = e.Data
		}
		code := http.StatusUnprocessableEntity
		switch e.Code {
		case "bad_args":
			code = 400
		case "unknown_op":
			code = 404
		case "needs_confirm", "paused", "user_only":
			code = 409
		}
		reply(w, code, out)
		return
	}
	reply(w, 200, map[string]any{"ok": true, "text": res.Text, "data": res.Data})
}

// upload stores a file dropped on the window and returns its path, which install or push then use.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(filepath.Clean("/" + r.URL.Query().Get("name")))
	if name == "." || name == string(filepath.Separator) || strings.ContainsAny(name, `:*?"<>|`) {
		reply(w, 400, map[string]any{"ok": false, "error": "文件名无效"})
		return
	}
	root := filepath.Join(s.App.Dir, "uploads")
	if list, err := os.ReadDir(root); err == nil { // drop leftovers of earlier days
		for _, e := range list {
			if i, err := e.Info(); err == nil && time.Since(i.ModTime()) > 24*time.Hour {
				os.RemoveAll(filepath.Join(root, e.Name()))
			}
		}
	}
	dir := filepath.Join(root, strconv.FormatInt(time.Now().UnixNano(), 36))
	err := os.MkdirAll(dir, 0o700)
	var f *os.File
	if err == nil {
		f, err = os.Create(filepath.Join(dir, name))
	}
	if err == nil {
		_, err = io.Copy(f, r.Body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	reply(w, 200, map[string]any{"ok": true, "path": filepath.Join(dir, name)})
}
