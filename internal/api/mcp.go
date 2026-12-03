package api

import (
	"github.com/go-chi/chi/v5"
	"github.com/qiansi/app/internal/mcp"
)

// registerMCP 挂载 MCP（Model Context Protocol）端点。
//
// 端点本身不区分是否配置令牌：未配置 QIANSI_TOKEN 时 mcp.New 返回的 handler
// 直接回 503。这样「默认开放」只影响浏览器同源的 /api，不会顺带把整库只读
// 能力暴露给同网络的任意进程——MCP 客户端没有浏览器同源这层保护。
func (a *API) registerMCP(r chi.Router) {
	h := mcp.New(a.Store, a.Cfg.Token, a.Cfg.MCPWrite)
	r.Handle("/mcp", h)
	// 尾斜杠也交给 MCP：否则 /mcp/ 会落到 SPA 的 /* 兜底，浏览器里显示
	// 「页面不存在」，客户端则可能拿到一份 HTML 而不是 JSON-RPC 错误。
	r.Handle("/mcp/", h)
}
