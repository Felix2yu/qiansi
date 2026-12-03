// Package mcp 实现牵丝的 MCP（Model Context Protocol）服务端。
//
// 设计约束（完整说明见 .github/MCP.md）：
//   - 只读：v1 不提供任何写/删工具。牵丝存的是人际关系与礼金账本，
//     让 AI 客户端直接改数据，误操作的代价远高于少一个工具；
//   - 无状态：Streamable HTTP 单次 POST 应答，不分配 Mcp-Session-Id、不做 SSE 推送，
//     与单文件二进制的部署形态一致，也避免长连接与反代超时问题；
//   - 必须鉴权：QIANSI_TOKEN 未配置时端点直接 503，绝不因「本机默认开放」而裸奔；
//   - 协议：2025-06-18，只实现 initialize / ping / tools.list / tools.call。
package mcp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"

	"github.com/qiansi/app/internal/store"
)

// ProtocolVersion 是服务端优先支持的 MCP 协议版本。
const ProtocolVersion = "2025-06-18"

// Version 是 serverInfo 里回报的构建版本，由 cmd/server 在启动时注入。
var Version = "dev"

// supportedVersions 覆盖近三个正式版本。initialize 时若客户端版本在列则原样回，
// 否则回 ProtocolVersion 由客户端决定是否继续——规范要求服务端只能回自己支持的版本。
var supportedVersions = map[string]bool{
	"2025-06-18": true,
	"2025-03-26": true,
	"2024-11-05": true,
}

const (
	serverName = "qiansi"
	maxBody    = 4 << 20 // 4 MiB，工具参数不该接近这个量级
)

// JSON-RPC 2.0 错误码。
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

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

// Server 是 MCP 端点的 http.Handler。
type Server struct {
	store      *store.Store
	token      string
	version    string
	allowWrite bool
	tools      []toolDef
	byName     map[string]toolFunc
}

// New 构造 MCP 端点。token 为空时所有请求返回 503（fail closed）。
// allowWrite 为 false 时只注册只读工具，写工具从 tools/list 中消失。
func New(st *store.Store, token string, allowWrite bool) http.Handler {
	s := &Server{store: st, token: token, version: Version, allowWrite: allowWrite}
	s.registerTools(allowWrite)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.token == "" {
		writeRPCError(w, http.StatusServiceUnavailable, nil, codeInternalError,
			"MCP 未启用：请先设置 QIANSI_TOKEN，MCP 客户端需用 Bearer 令牌访问")
		return
	}
	if r.Method != http.MethodPost {
		// Streamable HTTP 的 GET 用于服务端主动推送 SSE；本实现无状态，不提供。
		w.Header().Set("Allow", "POST")
		writeRPCError(w, http.StatusMethodNotAllowed, nil, codeInvalidRequest, "MCP 端点只接受 POST")
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="qiansi-mcp"`)
		writeRPCError(w, http.StatusUnauthorized, nil, codeInvalidRequest, "unauthorized")
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeRPCError(w, http.StatusUnsupportedMediaType, nil, codeInvalidRequest, "Content-Type 必须是 application/json")
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersions[v] {
		writeRPCError(w, http.StatusBadRequest, nil, codeInvalidRequest, "不支持的 MCP-Protocol-Version: "+v)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeRPCError(w, http.StatusRequestEntityTooLarge, nil, codeInvalidRequest, "请求体过大")
		return
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		writeRPCError(w, http.StatusBadRequest, nil, codeParseError, "空的 JSON-RPC 请求")
		return
	}
	// 2025-06-18 起移除了批量请求；显式拒绝，避免客户端误以为部分成功。
	if body[0] == '[' {
		writeRPCError(w, http.StatusBadRequest, nil, codeInvalidRequest, "不支持批量 JSON-RPC 请求")
		return
	}

	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeParseError, "JSON 解析失败")
		return
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		writeRPCError(w, http.StatusBadRequest, req.ID, codeInvalidRequest, "无效的 JSON-RPC 请求")
		return
	}

	// 通知没有 id，规范要求不返回响应体。initialized 等通知都走这里。
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	result, rerr := s.handle(r.Context(), &req)
	if rerr != nil {
		writeRPCError(w, http.StatusOK, req.ID, rerr.Code, rerr.Message)
		return
	}
	writeResult(w, req.ID, result)
}

func (s *Server) handle(ctx context.Context, req *request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return s.initialize(req.Params), nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolDescriptors()}, nil
	case "tools/call":
		return s.callTool(ctx, req.Params)
	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "不支持的方法: " + req.Method}
	}
}

func (s *Server) initialize(raw json.RawMessage) any {
	version := ProtocolVersion
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) == nil && supportedVersions[p.ProtocolVersion] {
		version = p.ProtocolVersion
	}
	writeHint := "当前为只读模式，写工具未启用。"
	if s.allowWrite {
		writeHint = "写工具只支持新增记录（对话、提醒、打卡、联系人、账目、往来），不支持修改或删除；" +
			"调用前请先向用户确认要写入的内容。"
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    serverName,
			"version": s.version,
		},
		"instructions": "牵丝是个人人际关系与往来账本。所有金额单位为「分」(fen)，" +
			"日期为 YYYY-MM-DD 或 RFC3339。先用 qiansi_search 或 qiansi_list_people 定位联系人，再用 id 查详情。" +
			writeHint,
	}
}

func (s *Server) callTool(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call 缺少 name"}
	}
	fn, ok := s.byName[p.Name]
	if !ok {
		return nil, &rpcError{Code: codeInvalidParams, Message: "未知工具: " + p.Name}
	}
	args := map[string]any{}
	if len(p.Arguments) > 0 && string(p.Arguments) != "null" {
		dec := json.NewDecoder(bytes.NewReader(p.Arguments))
		dec.UseNumber()
		if err := dec.Decode(&args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "arguments 必须是对象"}
		}
	}
	v, err := fn(ctx, s.store, args)
	if err != nil {
		// 工具执行失败按 MCP 约定放在 result.isError 里，而不是 JSON-RPC error：
		// 客户端（模型）能读到文本并自行纠正，例如把联系人姓名换成 id。
		var te *toolError
		msg := "工具执行失败，请稍后重试"
		if errors.As(err, &te) {
			msg = te.msg
			if te.cause != nil {
				log.Printf("[mcp] tool %s: %v", p.Name, te.cause)
			}
		} else {
			log.Printf("[mcp] tool %s: %v", p.Name, err)
		}
		return map[string]any{
			"content": []any{map[string]any{"type": "text", "text": msg}},
			"isError": true,
		}, nil
	}
	text, err := json.Marshal(v)
	if err != nil {
		log.Printf("[mcp] tool %s marshal: %v", p.Name, err)
		return nil, &rpcError{Code: codeInternalError, Message: "结果序列化失败"}
	}
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": string(text)}},
		"isError": false,
	}, nil
}

func (s *Server) authorized(r *http.Request) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if got == "" {
		got = r.Header.Get("X-Qiansi-Token")
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func writeResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response{JSONRPC: "2.0", ID: id, Result: result})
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
