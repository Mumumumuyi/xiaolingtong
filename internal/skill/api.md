# 小灵通的 MCP 与 HTTP 接口

功能名和参数与命令行完全一致，见 [commands.md](commands.md)。参数名里的短横线在 JSON 里写成下划线，例如 `--wait-for` 是 `wait_for`。

## MCP

本地进程方式（stdio），适合写进 agent 的 MCP 配置：

```json
{ "mcpServers": { "xiaolingtong": { "command": "{{XLT_JSON}}", "args": ["mcp"] } } }
```

Claude Code：`claude mcp add xiaolingtong -- "{{XLT}}" mcp`
Codex：`codex mcp add xiaolingtong -- "{{XLT}}" mcp`

常用功能各是一个工具（`phone_ui`、`phone_tap`……），其余通过 `phone_more` 调用。截图会直接以图片返回。

也可以用 HTTP 方式连接 `http://127.0.0.1:<端口>/mcp`，请求头带 `Authorization: Bearer <令牌>`。

## HTTP

`xlt api` 会输出地址和令牌。只接受来自本机的请求。

```bash
curl -s -X POST "$URL/api/v1/op/tap" -H "Authorization: Bearer $TOKEN" -d '{"target":"登录"}'
```

- 成功：`{"ok":true,"text":"给人或 agent 读的结果","data":{…}}`
- 失败：`{"ok":false,"code":"not_found","error":"说明"}`，HTTP 状态码不是 200
- 批量：`POST /api/v1/op/batch`，`{"steps":["tap 登录",{"op":"type","args":{"text":"hi","into":"#name"}}]}`
- 截图要直接拿图片数据时加 `"base64":true`

| 地址 | 内容 |
| --- | --- |
| `GET /api/v1/ops` | 全部功能和参数（JSON Schema） |
| `GET /api/v1/openapi.json` | OpenAPI 3.1 描述，可导入其它工具 |
| `GET /api/v1/manual` | 功能手册（Markdown） |
| `GET /ws?token=` | 投屏窗口用的实时画面和事件 |
