package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qiansi/app/internal/config"
	"github.com/qiansi/app/internal/store"
	"github.com/qiansi/app/internal/testdb"
)

func TestMCPDisabledWithoutToken(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.do(http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "ping",
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

func TestMCPDisabledWithoutTokenOnSlashPath(t *testing.T) {
	// 浏览器/反代常把 /mcp 补成 /mcp/；这条路径也必须由 MCP 处理，
	// 不能落到 SPA 兜底显示「页面不存在」。
	ts := newTestServer(t)
	for _, path := range []string{"/mcp", "/mcp/"} {
		rec := ts.do(http.MethodPost, path, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "ping",
		})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503: %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestMCPSlashPathWithToken(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		DataDir: dir,
		DBPath:  filepath.Join(dir, "qiansi.db"),
		Uploads: filepath.Join(dir, "uploads"),
		Backups: filepath.Join(dir, "backups"),
		Token:   "secret",
	}
	h := New(store.New(testdb.New(t)), cfg)

	// GET /mcp/ 应返回 MCP 的 405，而不是 SPA 的 HTML。
	req := httptest.NewRequest(http.MethodGet, "/mcp/", nil)
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp/ status = %d, want 405: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "text/html") {
		t.Fatalf("GET /mcp/ fell through to SPA: %q", ct)
	}

	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	req = httptest.NewRequest(http.MethodPost, "/mcp/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /mcp/ status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestMCPRequiresBearerToken(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		DataDir: dir,
		DBPath:  filepath.Join(dir, "qiansi.db"),
		Uploads: filepath.Join(dir, "uploads"),
		Backups: filepath.Join(dir, "backups"),
		Token:   "secret",
	}
	h := New(store.New(testdb.New(t)), cfg)

	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, path := range []string{"/mcp", "/mcp/"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s no token status = %d, want 401", path, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("with token status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
