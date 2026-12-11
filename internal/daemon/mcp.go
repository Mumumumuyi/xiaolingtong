package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"xiaolingtong/internal/ops"
)

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// mcp implements the Model Context Protocol over streamable HTTP, without sessions.
func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	var q rpcRequest
	if err != nil || json.Unmarshal(b, &q) != nil {
		reply(w, 400, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
		return
	}
	if len(q.ID) == 0 { // a notification needs no answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, code, msg := s.rpc(r.Context(), q)
	out := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	if code != 0 {
		out["error"] = map[string]any{"code": code, "message": msg}
	} else {
		out["result"] = res
	}
	reply(w, 200, out)
}

func (s *Server) rpc(ctx context.Context, q rpcRequest) (any, int, string) {
	switch q.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(q.Params, &p)
		v := p.ProtocolVersion
		if v != "2024-11-05" && v != "2025-03-26" && v != "2025-06-18" && v != "2025-11-25" {
			v = "2025-06-18"
		}
		return map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "xiaolingtong", "title": "小灵通", "version": Version}, "instructions": ops.Brief}, 0, ""
	case "ping":
		return map[string]any{}, 0, ""
	case "tools/list":
		return map[string]any{"tools": ops.Tools()}, 0, ""
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(q.Params, &p); err != nil {
			return nil, -32602, err.Error()
		}
		name, args := strings.TrimPrefix(p.Name, "phone_"), p.Arguments
		if args == nil {
			args = map[string]any{}
		}
		if name == "more" {
			name, _ = args["op"].(string)
			a, _ := args["args"].(map[string]any)
			if a == nil {
				a = map[string]any{}
			}
			args = a
			if name == "" || name == "help" {
				return toolText(ops.Help(""), false), 0, ""
			}
		}
		res, err := s.App.Run(ctx, "mcp", name, args)
		if err != nil {
			e := ops.AsError(err)
			return toolText("["+e.Code+"] "+e.Msg, true), 0, ""
		}
		content := []any{map[string]any{"type": "text", "text": res.Text}}
		if res.Image != nil {
			content = append(content, map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(res.Image), "mimeType": res.Mime})
		}
		return map[string]any{"content": content}, 0, ""
	}
	return nil, -32601, "method not found: " + q.Method
}

func toolText(s string, isErr bool) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}, "isError": isErr}
}
