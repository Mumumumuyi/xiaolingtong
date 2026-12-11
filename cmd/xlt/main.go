// Command xlt is 小灵通: a command line for agents, the background service and the mirror window.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"xiaolingtong/internal/daemon"
	"xiaolingtong/internal/ops"
	"xiaolingtong/internal/skill"
)

// gui is set at build time for the double-clickable program without a console.
var gui string

const intro = `小灵通：把安卓手机投到电脑上操作，并让 AI agent 完整操控手机。

AI agent 请先运行一次：
  xlt skill install          把使用手册安装成你的 skill（自动识别 Claude / Codex）
  xlt skill install --dir <你的 skills 文件夹>
  xlt skill show             或者直接阅读手册，不安装

常用：
  xlt devices                查看手机
  xlt ui                     读取当前界面
  xlt tap 登录               点击
  xlt window                 打开投屏窗口

其它：
  xlt help [功能]            全部功能 / 某个功能的用法
  xlt mcp                    以 MCP 服务方式运行（stdio）
  xlt api                    显示 HTTP 接口地址和令牌
  xlt quit                   退出后台服务
任何功能加 --json 可得到结构化结果`

func main() {
	dir := os.Getenv("XLT_HOME")
	if dir == "" {
		base, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows
		if err != nil {
			fail(err)
		}
		dir = filepath.Join(base, "xiaolingtong")
	}
	args := os.Args[1:]
	if gui != "" && len(args) == 0 {
		args = []string{"window"}
	}
	if len(args) == 0 {
		fmt.Println(intro)
		return
	}
	var err error
	switch args[0] {
	case "help", "-h", "--help":
		if len(args) > 1 {
			fmt.Println(ops.Help(args[1]))
		} else {
			fmt.Println(intro + "\n\n" + ops.Help(""))
		}
	case "version", "--version":
		fmt.Println("小灵通 " + daemon.Version)
	case "serve":
		err = serve(dir)
	case "quit":
		err = quit(dir)
	case "api":
		var c *client
		if c, err = connect(dir); err == nil {
			fmt.Printf("URL=%s\nTOKEN=%s\n", c.url, c.token)
		}
	case "skill":
		err = skillCmd(args[1:])
	case "mcp":
		err = mcp(dir)
	case "window", "window-here":
		// The console program asks the service to open the window, so that the command returns at once.
		if gui != "" || args[0] == "window-here" {
			err = window(dir, args[1:])
		} else {
			err = runOp(dir, args)
		}
	default:
		err = runOp(dir, args)
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	if gui != "" {
		alert(err.Error())
	} else {
		fmt.Fprintln(os.Stderr, "错误："+err.Error())
	}
	os.Exit(1)
}

func self() string {
	p, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return p
}

// cli returns the console program, also when called from the window program beside it.
func cli() string {
	p := filepath.Join(filepath.Dir(self()), "xlt.exe")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return self()
}

func serve(dir string) error {
	if c, err := find(dir); err == nil {
		return fmt.Errorf("后台服务已在运行：%s", c.url)
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "logs", "service.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	log.SetOutput(f)
	debug.SetCrashOutput(f, debug.CrashOptions{}) // this process has no console to print a crash to
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = daemon.Run(ctx, dir, func(id string) error { return spawnWindow(id) })
	if err != nil {
		log.Print(err)
	}
	return err
}

// client talks to the background service.
type client struct {
	url, token string
}

func (c *client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	r, err := http.NewRequestWithContext(ctx, method, c.url+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("X-Xlt-Client", "cli")
	res, err := direct.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return res.StatusCode, b, err
}

// direct ignores proxy settings: the service is always on this computer.
var direct = &http.Client{Transport: &http.Transport{Proxy: nil}}

// find returns the running service of the same version.
func find(dir string) (*client, error) {
	b, err := os.ReadFile(ops.ConfigPath(dir))
	if err != nil {
		return nil, err
	}
	var cfg ops.Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, err
	}
	c := &client{fmt.Sprintf("http://127.0.0.1:%d", cfg.Port), cfg.Token}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	code, b, err := c.do(ctx, "GET", "/api/v1/ping", nil)
	if err != nil {
		return nil, err
	}
	var p struct{ Version string }
	if code != 200 || json.Unmarshal(b, &p) != nil {
		return nil, fmt.Errorf("端口 %d 上不是小灵通", cfg.Port)
	}
	if p.Version != daemon.Version {
		// An older service would not know this program's functions.
		c.do(ctx, "POST", "/api/v1/quit", nil)
		time.Sleep(1500 * time.Millisecond)
		return nil, fmt.Errorf("后台服务版本 %s 已过时", p.Version)
	}
	return c, nil
}

// connect returns the service, starting it when needed.
func connect(dir string) (*client, error) {
	if c, err := find(dir); err == nil {
		return c, nil
	}
	if err := spawn(cli(), "serve"); err != nil {
		return nil, fmt.Errorf("启动后台服务失败：%w", err)
	}
	var last error
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		c, err := find(dir)
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, fmt.Errorf("后台服务没有启动：%v。日志在 %s", last, filepath.Join(dir, "logs", "service.log"))
}

func quit(dir string) error {
	c, err := find(dir)
	if err != nil {
		fmt.Println("后台服务没有在运行")
		return nil
	}
	_, _, err = c.do(context.Background(), "POST", "/api/v1/quit", nil)
	if err == nil {
		fmt.Println("后台服务已退出，手机屏幕已恢复")
	}
	return err
}

// pathParams are arguments naming files on this computer. The service runs elsewhere, so relative paths are resolved here.
var pathParams = map[string]string{"install": "files", "push": "local", "pull": "local", "screenshot": "out", "record": "out"}

func runOp(dir string, words []string) error {
	asJSON := false
	var rest []string
	for i, w := range words[1:] {
		if w == "--" {
			rest = append(rest, words[1+i:]...)
			break
		}
		if w == "--json" {
			asJSON = true
			continue
		}
		rest = append(rest, w)
	}
	o := ops.Find(words[0])
	args := map[string]any{}
	if o != nil {
		for _, w := range rest {
			if w == "--help" || w == "-h" {
				fmt.Println(ops.Help(o.Name))
				return nil
			}
		}
		var err error
		if args, err = o.ParseArgs(rest); err != nil {
			return err
		}
		if k := pathParams[o.Name]; k != "" {
			switch v := args[k].(type) {
			case string:
				args[k] = absolute(v)
			case []any:
				for i := range v {
					v[i] = absolute(fmt.Sprint(v[i]))
				}
			}
		}
	}
	c, err := connect(dir)
	if err != nil {
		return err
	}
	body, err := json.Marshal(args)
	if err != nil {
		return err
	}
	_, b, err := c.do(context.Background(), "POST", "/api/v1/op/"+words[0], body)
	if err != nil {
		return err
	}
	var r struct {
		OK    bool
		Text  string
		Code  string
		Error string
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("后台服务返回了无法识别的内容：%s", b)
	}
	if asJSON {
		var v any
		json.Unmarshal(b, &v)
		fmt.Println(ops.JSON(v))
		if !r.OK {
			os.Exit(1)
		}
		return nil
	}
	if !r.OK {
		return fmt.Errorf("[%s] %s", r.Code, r.Error)
	}
	fmt.Println(r.Text)
	return nil
}

func absolute(p string) string {
	if a, err := filepath.Abs(p); err == nil && p != "" {
		return a
	}
	return p
}

// mcp bridges a stdio MCP client to the service.
func mcp(dir string) error {
	c, err := connect(dir)
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	out := make(chan []byte)
	go func() {
		for b := range out {
			os.Stdout.Write(append(bytes.TrimSpace(b), '\n'))
		}
	}()
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			go func() {
				_, b, err := c.do(context.Background(), "POST", "/mcp", line)
				var op *net.OpError
				if errors.As(err, &op) && op.Op == "dial" { // the service is gone and never saw the request
					if n, e := connect(dir); e == nil {
						_, b, err = n.do(context.Background(), "POST", "/mcp", line)
					}
				}
				if err != nil {
					var q struct {
						ID json.RawMessage `json:"id"`
					}
					if json.Unmarshal(line, &q) != nil || len(q.ID) == 0 {
						return
					}
					b, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": map[string]any{"code": -32000,
						"message": "与后台服务的连接中断，操作可能已执行也可能没有，请先查看手机界面再决定是否重试：" + err.Error()}})
				}
				if len(bytes.TrimSpace(b)) > 0 {
					out <- b
				}
			}()
		}
		if err != nil {
			time.Sleep(300 * time.Millisecond) // let the last answers out
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func skillCmd(args []string) error {
	exe := cli()
	if len(args) == 0 {
		args = []string{"show"}
	}
	if args[0] == "show" {
		fmt.Println(skill.Files(exe)["SKILL.md"])
		return nil
	}
	if args[0] != "install" {
		return fmt.Errorf("用法：xlt skill install [--target claude|codex|agents] [--dir 文件夹] 或 xlt skill show")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dirs := map[string]string{}
	for i := 1; i < len(args); i++ {
		k, v, ok := strings.Cut(args[i], "=")
		if !ok && i+1 < len(args) {
			i++
			v = args[i]
		}
		switch k {
		case "--dir":
			dirs[v] = absolute(v)
		case "--target":
			d := skill.Targets(home, true)[v]
			if d == "" {
				return fmt.Errorf("不认识 %q，可用 claude、codex、agents，或用 --dir 指定文件夹", v)
			}
			dirs[v] = d
		default:
			return fmt.Errorf("不认识选项 %s", k)
		}
	}
	if len(dirs) == 0 {
		if dirs = skill.Targets(home, false); len(dirs) == 0 {
			return fmt.Errorf("没有找到 Claude 或 Codex，请用 --dir 指定你的 skills 文件夹")
		}
	}
	for _, d := range dirs {
		p, err := skill.Install(d, exe)
		if err != nil {
			return err
		}
		fmt.Println("已安装 skill：" + p)
	}
	fmt.Println("重新打开会话后会自动加载；现在就要用，请直接阅读上面的 SKILL.md")
	return nil
}
