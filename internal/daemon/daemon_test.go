package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xiaolingtong/internal/device"
	"xiaolingtong/internal/ops"
)

func testServer(t *testing.T) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	app := ops.NewApp(dir, ops.Config{Port: 41999, Token: "secret"})
	app.Manager = device.NewManager(ctx, "test", nil)
	return &Server{App: app, stop: cancel}
}

func call(h http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:41999"
	for k, v := range header {
		if k == "Host" {
			r.Host = v
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGuard(t *testing.T) {
	h := testServer(t).handler()
	auth := "Bearer secret"
	for _, c := range []struct {
		name, path string
		header     map[string]string
		want       int
	}{
		{"token", "/api/v1/ping", map[string]string{"Authorization": auth}, 200},
		{"no token", "/api/v1/ping", nil, 401},
		{"wrong token", "/api/v1/ping", map[string]string{"Authorization": "Bearer x"}, 401},
		{"rebinding", "/api/v1/ping", map[string]string{"Authorization": auth, "Host": "evil.example:41999"}, 403},
		{"foreign page", "/api/v1/ping", map[string]string{"Authorization": auth, "Origin": "https://evil.example"}, 403},
		{"mcp without token", "/mcp", nil, 401},
		{"socket without token", "/ws", nil, 401},
		{"page", "/", nil, 200},
	} {
		if got := call(h, "GET", c.path, "", c.header).Code; got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestMCP(t *testing.T) {
	h := testServer(t).handler()
	auth := map[string]string{"Authorization": "Bearer secret"}
	get := func(body string) map[string]any {
		w := call(h, "POST", "/mcp", body, auth)
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		return m
	}
	init := get(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if init["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Errorf("initialize: %v", init)
	}
	tools := get(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, x := range tools {
		names[x.(map[string]any)["name"].(string)] = true
	}
	for _, n := range []string{"phone_ui", "phone_tap", "phone_blackout", "phone_more"} {
		if !names[n] {
			t.Errorf("missing tool %s", n)
		}
	}
	bad := get(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"phone_tap","arguments":{}}}`)
	if bad["result"].(map[string]any)["isError"] != true {
		t.Errorf("missing argument accepted: %v", bad)
	}
	if w := call(h, "POST", "/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, auth); w.Code != 202 {
		t.Errorf("notification: %d", w.Code)
	}
}

func TestUploadNameStaysInside(t *testing.T) {
	h := testServer(t).handler()
	w := call(h, "POST", "/api/v1/upload?name=..%2F..%2Fevil.apk", "x", map[string]string{"Authorization": "Bearer secret"})
	var m struct{ Path string }
	json.Unmarshal(w.Body.Bytes(), &m)
	if w.Code != 200 || strings.Contains(m.Path, "..") || !strings.Contains(m.Path, "uploads") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
