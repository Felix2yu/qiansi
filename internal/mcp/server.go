// Package mcp 实现牵丝的 MCP（Model Context Protocol）服务端。
//
// 实现对齐 .github/docs/mcp-contract.md：官方 go-sdk、无状态 Streamable HTTP、
// 工具注解来自 toolDef（只读/写、幂等、破坏性）。安全约束：
//   - 必须鉴权：QIANSI_TOKEN 未配置时端点直接 503，绝不因「本机默认开放」而裸奔；
//   - 无状态：不分配 Mcp-Session-Id、响应 application/json，与单文件二进制部署一致；
//   - 协议版本收敛在 2024-11-05 ~ 2025-06-18（与历史实现一致，不广告新版本）。
package mcp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/qiansi/app/internal/store"
)

// ProtocolVersion 是服务端优先支持的 MCP 协议版本。
const ProtocolVersion = "2025-06-18"

// Version 是 serverInfo 里回报的构建版本，由 cmd/server 在启动时注入。
var Version = "dev"

// supportedVersions 与历史实现一致：覆盖近三个正式版本。initialize 时若客户端版本
// 在列则原样回，否则回最新的 2025-06-18，由客户端决定是否继续。
var supportedVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const (
	serverName = "qiansi"
	maxBody    = 4 << 20 // 4 MiB，工具参数不该接近这个量级
)

// JSON-RPC 2.0 错误码（保留给未配置令牌/鉴权失败的网关响应与测试使用）。
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// gateHandler 在 SDK 之前做 fail-closed 与 Bearer 鉴权：
// token 为空直接 503；凭据不对 401 + WWW-Authenticate。
type gateHandler struct {
	token string
	next  http.Handler
}

// New 构造 MCP 端点。token 为空时所有请求返回 503（fail closed）。
// allowWrite 为 false 时只注册只读工具，写工具从 tools/list 中消失。
func New(st *store.Store, token string, allowWrite bool) http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: Version},
		&mcp.ServerOptions{
			Instructions:              instructions(allowWrite),
			SupportedProtocolVersions: supportedVersions,
		})

	for _, td := range allTools(allowWrite) {
		td := td
		destructive := td.destructive
		openWorld := false
		mcp.AddTool(srv, &mcp.Tool{
			Name:        td.name,
			Description: td.description,
			InputSchema: td.schema,
			// 写工具 readOnlyHint=false：客户端会据此在调用前向用户确认；
			// 删除类再标 destructiveHint，提示后果不可逆（牵丝实际是软删除）。
			Annotations: &mcp.ToolAnnotations{
				ReadOnlyHint:    !td.write,
				DestructiveHint: &destructive,
				IdempotentHint:  !td.write || td.idempotent,
				OpenWorldHint:   &openWorld,
			},
		}, func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, any, error) {
			return runTool(ctx, st, td, args)
		})
	}

	h := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			Stateless:                  true,
			JSONResponse:               true,
			MaxRequestBodyBytes:        maxBody,
			DisableLocalhostProtection: true, // 令牌是必选的，门禁由 gateHandler 承担
		},
	)
	return &gateHandler{token: token, next: h}
}

func instructions(allowWrite bool) string {
	writeHint := "当前为只读模式，写工具未启用。"
	if allowWrite {
		writeHint = "写工具中新增直接写入；修改/删除默认 dry_run=true 只返回预览，" +
			"确认后传 dry_run=false 执行；调用前请先向用户确认要写入的内容。"
	}
	return "牵丝是个人人际关系与往来账本。所有金额单位为「分」(fen)，" +
		"日期为 YYYY-MM-DD 或 RFC3339。先用 qiansi_search 或 qiansi_list_people 定位联系人，再用 id 查详情。" +
		writeHint
}

func (g *gateHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if g.token == "" {
		writeRPCError(w, http.StatusServiceUnavailable, nil, codeInternalError,
			"MCP 未启用：请先设置 QIANSI_TOKEN，MCP 客户端需用 Bearer 令牌访问")
		return
	}
	if !authorized(r, g.token) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="qiansi-mcp"`)
		writeRPCError(w, http.StatusUnauthorized, nil, codeInvalidRequest, "unauthorized")
		return
	}
	// 2025-06-18 起移除了批量请求；SDK 为兼容旧版本仍接受批量，这里显式拒绝，
	// 避免客户端误以为部分成功（与迁移前行为一致）。
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			writeRPCError(w, http.StatusRequestEntityTooLarge, nil, codeInvalidRequest, "请求体过大")
			return
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			writeRPCError(w, http.StatusBadRequest, nil, codeInvalidRequest, "不支持批量 JSON-RPC 请求")
			return
		}
		// 未知方法按旧行为回 JSON-RPC -32601（SDK 在无会话形态下会回 HTTP 400 纯文本）；
		// 旧实现只实现这四个方法 + 通知，resources/list 等其他方法同样不在白名单。
		var probe struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
		}
		if json.Unmarshal(trimmed, &probe) == nil && probe.Method != "" && !knownMethod(probe.Method) {
			if len(probe.ID) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			writeRPCError(w, http.StatusOK, probe.ID, codeMethodNotFound, "不支持的方法: "+probe.Method)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	g.next.ServeHTTP(w, r)
}

// authorized 支持标准 Bearer（严格整串比较，缺前缀即拒）；存量客户端仍可用 X-Qiansi-Token。
func authorized(r *http.Request, token string) bool {
	if auth := r.Header.Get("Authorization"); auth != "" {
		return subtle.ConstantTimeCompare([]byte(auth), []byte("Bearer "+token)) == 1
	}
	got := r.Header.Get("X-Qiansi-Token")
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// runTool 调用既有 map 入参的工具实现，并复刻错误脱敏约定：
// 参数类错误原样给客户端；内部故障只回通用文案，细节写服务端日志。
func runTool(ctx context.Context, st *store.Store, td toolDef, args map[string]any) (*mcp.CallToolResult, any, error) {
	v, err := td.run(ctx, st, args)
	if err != nil {
		// 工具执行失败按 MCP 约定放在 result.isError 里，而不是 JSON-RPC error：
		// 客户端（模型）能读到文本并自行纠正，例如把联系人姓名换成 id。
		var te *toolError
		if errors.As(err, &te) {
			if te.cause != nil {
				log.Printf("[mcp] tool %s: %v", td.name, te.cause)
			}
			return nil, nil, errors.New(te.msg)
		}
		log.Printf("[mcp] tool %s: %v", td.name, err)
		return nil, nil, errors.New("工具执行失败，请稍后重试")
	}
	text, err := json.Marshal(v)
	if err != nil {
		log.Printf("[mcp] tool %s marshal: %v", td.name, err)
		return nil, nil, errors.New("结果序列化失败")
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(text)}},
	}, nil, nil
}

func knownMethod(m string) bool {
	switch m {
	case "initialize", "ping", "tools/list", "tools/call", "notifications/initialized":
		return true
	}
	return false
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
}
