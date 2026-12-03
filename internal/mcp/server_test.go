package mcp

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/qiansi/app/internal/store"
	"github.com/qiansi/app/internal/testdb"
)

const testToken = "test-token"

func newTestServer(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st := store.New(testdb.New(t))
	return New(st, testToken, true), st
}

func do(t *testing.T, h http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeResp(t *testing.T, rec *httptest.ResponseRecorder) rpcResp {
	t.Helper()
	var out rpcResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

type callResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func callTool(t *testing.T, h http.Handler, name string, args map[string]any) callResult {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  params,
	})
	rec := do(t, h, testToken, string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d, body = %s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	if resp.Error != nil {
		t.Fatalf("tools/call rpc error = %+v", resp.Error)
	}
	var out callResult
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return out
}

func TestDisabledWithoutToken(t *testing.T) {
	st := store.New(testdb.New(t))
	h := New(st, "", true)
	rec := do(t, h, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestAuth(t *testing.T) {
	h, _ := newTestServer(t)
	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"wrong", "nope", http.StatusUnauthorized},
		{"ok", testToken, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, h, tc.token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestInitialize(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, testToken, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"t","version":"1"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result.ProtocolVersion != "2025-03-26" {
		t.Errorf("protocolVersion = %q, want echoed 2025-03-26", result.ProtocolVersion)
	}
	if result.ServerInfo.Name != "qiansi" {
		t.Errorf("server name = %q", result.ServerInfo.Name)
	}
}

func TestInitializeUnknownVersionFallsBack(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, testToken, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(decodeResp(t, rec).Result, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result.ProtocolVersion != ProtocolVersion {
		t.Errorf("protocolVersion = %q, want %q", result.ProtocolVersion, ProtocolVersion)
	}
}

func TestNotificationAccepted(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, testToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("notification body = %q, want empty", rec.Body.String())
	}
}

func TestToolsList(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, testToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var result struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint    bool `json:"readOnlyHint"`
				DestructiveHint bool `json:"destructiveHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(decodeResp(t, rec).Result, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(result.Tools) < 30 {
		t.Fatalf("tools = %d, want >= 30", len(result.Tools))
	}
	readOnly := map[string]bool{}
	destructive := map[string]bool{}
	for _, tool := range result.Tools {
		readOnly[tool.Name] = tool.Annotations.ReadOnlyHint
		destructive[tool.Name] = tool.Annotations.DestructiveHint
		if tool.Description == "" {
			t.Errorf("tool %s has empty description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Errorf("tool %s schema type = %v", tool.Name, tool.InputSchema["type"])
		}
	}
	for _, want := range []string{"qiansi_search", "qiansi_list_people", "qiansi_get_person", "qiansi_drift_list"} {
		if v, ok := readOnly[want]; !ok || !v {
			t.Errorf("missing or non-read-only tool %s", want)
		}
	}
	for _, want := range []string{
		"qiansi_add_memo", "qiansi_checkin_contact", "qiansi_create_reminder",
		"qiansi_create_person", "qiansi_create_transaction", "qiansi_create_event",
		"qiansi_update_person", "qiansi_update_event", "qiansi_update_transaction",
		"qiansi_update_memo", "qiansi_update_reminder",
	} {
		if v, ok := readOnly[want]; !ok || v {
			t.Errorf("missing or wrongly read-only write tool %s", want)
		}
	}
	for _, want := range []string{
		"qiansi_delete_person", "qiansi_delete_event", "qiansi_delete_transaction",
		"qiansi_delete_memo", "qiansi_delete_reminder",
	} {
		if v, ok := readOnly[want]; !ok || v {
			t.Errorf("missing or wrongly read-only delete tool %s", want)
		}
		if !destructive[want] {
			t.Errorf("delete tool %s should be destructive", want)
		}
	}
}

func TestReadOnlyModeHidesWriteTools(t *testing.T) {
	st := store.New(testdb.New(t))
	h := New(st, testToken, false)
	rec := do(t, h, testToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(decodeResp(t, rec).Result, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, tool := range result.Tools {
		if strings.HasPrefix(tool.Name, "qiansi_create_") ||
			strings.HasPrefix(tool.Name, "qiansi_update_") ||
			strings.HasPrefix(tool.Name, "qiansi_delete_") ||
			tool.Name == "qiansi_add_memo" || tool.Name == "qiansi_checkin_contact" {
			t.Fatalf("read-only mode exposed write tool %s", tool.Name)
		}
	}
}

func TestListPeopleReturnsData(t *testing.T) {
	h, st := newTestServer(t)
	if err := st.PersonCreate(t.Context(), &store.Person{Name: "张三", Grade: 3}); err != nil {
		t.Fatalf("create person: %v", err)
	}
	out := callTool(t, h, "qiansi_list_people", map[string]any{"query": "张"})
	if out.IsError {
		t.Fatalf("tool error: %s", out.Content[0].Text)
	}
	var data struct {
		People []struct {
			Name string `json:"name"`
		} `json:"people"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &data); err != nil {
		t.Fatalf("decode tool text: %v", err)
	}
	if len(data.People) != 1 || data.People[0].Name != "张三" {
		t.Fatalf("people = %+v", data.People)
	}
}

func TestGetPersonNotFoundIsToolError(t *testing.T) {
	h, _ := newTestServer(t)
	out := callTool(t, h, "qiansi_get_person", map[string]any{"person_id": "missing"})
	if !out.IsError {
		t.Fatalf("want isError true, got %+v", out)
	}
}

func TestUnknownToolAndMethod(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, testToken, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`)
	if resp := decodeResp(t, rec); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("unknown tool error = %+v", resp.Error)
	}
	rec = do(t, h, testToken, `{"jsonrpc":"2.0","id":4,"method":"resources/list"}`)
	if resp := decodeResp(t, rec); resp.Error == nil || resp.Error.Code != codeMethodNotFound {
		t.Fatalf("unknown method error = %+v", resp.Error)
	}
}

func TestWriteTools(t *testing.T) {
	h, st := newTestServer(t)
	ctx := t.Context()

	// 新增联系人。
	out := callTool(t, h, "qiansi_create_person", map[string]any{"name": "李四", "grade": 2})
	if out.IsError {
		t.Fatalf("create_person: %s", out.Content[0].Text)
	}
	var personRes struct {
		Person struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Grade int    `json:"grade"`
		} `json:"person"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &personRes); err != nil {
		t.Fatalf("decode person: %v", err)
	}
	pid := personRes.Person.ID
	if pid == "" || personRes.Person.Name != "李四" || personRes.Person.Grade != 2 {
		t.Fatalf("person = %+v", personRes.Person)
	}

	// 同名默认拒绝。
	out = callTool(t, h, "qiansi_create_person", map[string]any{"name": "李四"})
	if !out.IsError || !strings.Contains(out.Content[0].Text, "疑似重复") {
		t.Fatalf("duplicate person should be rejected, got %+v", out)
	}
	// allow_duplicate 后允许。
	out = callTool(t, h, "qiansi_create_person", map[string]any{"name": "李四", "allow_duplicate": true})
	if out.IsError {
		t.Fatalf("allow_duplicate: %s", out.Content[0].Text)
	}

	// 记一条承诺。
	out = callTool(t, h, "qiansi_add_memo", map[string]any{
		"person_id": pid, "content": "下周一起吃饭", "is_promise": true, "due_date": "2026-12-10",
	})
	if out.IsError {
		t.Fatalf("add_memo: %s", out.Content[0].Text)
	}
	memos, err := st.MemoList(ctx, pid, false, 10, 0)
	if err != nil {
		t.Fatalf("MemoList: %v", err)
	}
	if len(memos) != 1 || !memos[0].IsPromise || memos[0].DueDate != "2026-12-10" {
		t.Fatalf("memos = %+v", memos)
	}

	// 打卡两次都应成功（同一天幂等）。
	for i := 0; i < 2; i++ {
		out = callTool(t, h, "qiansi_checkin_contact", map[string]any{"person_id": pid})
		if out.IsError {
			t.Fatalf("checkin #%d: %s", i+1, out.Content[0].Text)
		}
	}

	// 记一笔借出。
	out = callTool(t, h, "qiansi_create_transaction", map[string]any{
		"person_id": pid, "kind": "loan", "direction": "out", "amount_fen": 10000, "title": "借款",
	})
	if out.IsError {
		t.Fatalf("create_transaction: %s", out.Content[0].Text)
	}
	txs, err := st.TransactionList(ctx, store.TxFilter{PersonID: pid})
	if err != nil {
		t.Fatalf("TransactionList: %v", err)
	}
	if len(txs) != 1 || txs[0].AmountFen != 10000 || txs[0].Settled {
		t.Fatalf("transactions = %+v", txs)
	}

	// 金额非法应被拒。
	out = callTool(t, h, "qiansi_create_transaction", map[string]any{
		"person_id": pid, "direction": "out", "amount_fen": 0,
	})
	if !out.IsError {
		t.Fatal("zero amount should be rejected")
	}

	// 新增往来并带开销。
	out = callTool(t, h, "qiansi_create_event", map[string]any{
		"title":           "李四婚礼",
		"event_date":      "2026-12-01",
		"participant_ids": []any{pid},
		"expense":         map[string]any{"amount_fen": 50000},
	})
	if out.IsError {
		t.Fatalf("create_event: %s", out.Content[0].Text)
	}
	events, err := st.EventList(ctx, store.EventFilter{PersonID: pid})
	if err != nil {
		t.Fatalf("EventList: %v", err)
	}
	if len(events) != 1 || events[0].ExpenseFen != 50000 {
		t.Fatalf("events = %+v", events)
	}
}

func TestWriteToolValidation(t *testing.T) {
	h, _ := newTestServer(t)

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"add_memo", map[string]any{"content": ""}, "content"},
		{"create_reminder", map[string]any{"title": "x"}, "due_at"},
		{"create_transaction", map[string]any{"person_id": "missing", "direction": "out", "amount_fen": 1}, "联系人不存在"},
		{"create_event", map[string]any{"title": "x", "event_date": "2026-02-30"}, "event_date"},
	}
	for _, tc := range cases {
		out := callTool(t, h, "qiansi_"+tc.name, tc.args)
		if !out.IsError || !strings.Contains(out.Content[0].Text, tc.want) {
			t.Errorf("%s: want error containing %q, got %+v", tc.name, tc.want, out)
		}
	}
}

func TestMutateDryRun(t *testing.T) {
	h, st := newTestServer(t)
	ctx := t.Context()

	out := callTool(t, h, "qiansi_create_person", map[string]any{"name": "赵六", "grade": 1})
	if out.IsError {
		t.Fatalf("create_person: %s", out.Content[0].Text)
	}
	var created struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &created); err != nil {
		t.Fatalf("decode person: %v", err)
	}
	pid := created.Person.ID

	// 默认 dry-run：返回差异，但不落库。
	out = callTool(t, h, "qiansi_update_person", map[string]any{"person_id": pid, "grade": 5})
	if out.IsError {
		t.Fatalf("update_person dry-run: %s", out.Content[0].Text)
	}
	var prev struct {
		DryRun  bool           `json:"dry_run"`
		Changes map[string]any `json:"changes"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if !prev.DryRun || prev.Changes["grade"] == nil {
		t.Fatalf("preview = %+v", prev)
	}
	if p, err := st.PersonGet(ctx, pid); err != nil || p.Grade != 1 {
		t.Fatalf("dry-run must not write: grade=%v err=%v", p.Grade, err)
	}

	// 显式 dry_run=false 才落库。
	out = callTool(t, h, "qiansi_update_person", map[string]any{"person_id": pid, "grade": 5, "dry_run": false})
	if out.IsError {
		t.Fatalf("update_person execute: %s", out.Content[0].Text)
	}
	if p, err := st.PersonGet(ctx, pid); err != nil || p.Grade != 5 {
		t.Fatalf("after update: grade=%v err=%v", p.Grade, err)
	}

	// 删除同样先预览：记录仍在。
	out = callTool(t, h, "qiansi_delete_person", map[string]any{"person_id": pid})
	if out.IsError {
		t.Fatalf("delete_person dry-run: %s", out.Content[0].Text)
	}
	var delPrev struct {
		DryRun bool   `json:"dry_run"`
		Impact string `json:"impact"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &delPrev); err != nil {
		t.Fatalf("decode delete preview: %v", err)
	}
	if !delPrev.DryRun || !strings.Contains(delPrev.Impact, "回收站") {
		t.Fatalf("delete preview = %+v", delPrev)
	}
	if _, err := st.PersonGet(ctx, pid); err != nil {
		t.Fatalf("dry-run delete must keep person: %v", err)
	}

	// 执行删除：软删除后 live 视图查不到。
	out = callTool(t, h, "qiansi_delete_person", map[string]any{"person_id": pid, "dry_run": false})
	if out.IsError {
		t.Fatalf("delete_person execute: %s", out.Content[0].Text)
	}
	if _, err := st.PersonGet(ctx, pid); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("after delete err = %v, want sql.ErrNoRows", err)
	}
}

func TestUpdateKeepsUnspecifiedFields(t *testing.T) {
	h, st := newTestServer(t)
	ctx := t.Context()

	out := callTool(t, h, "qiansi_create_person", map[string]any{"name": "孙七"})
	if out.IsError {
		t.Fatalf("create_person: %s", out.Content[0].Text)
	}
	var created struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &created); err != nil {
		t.Fatalf("decode person: %v", err)
	}
	pid := created.Person.ID

	// 建一笔账，只改标题，金额/类型/归属必须保持。
	out = callTool(t, h, "qiansi_create_transaction", map[string]any{
		"person_id": pid, "kind": "loan", "direction": "out", "amount_fen": 12345, "title": "原摘要",
	})
	if out.IsError {
		t.Fatalf("create_transaction: %s", out.Content[0].Text)
	}
	var txRes struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &txRes); err != nil {
		t.Fatalf("decode transaction: %v", err)
	}
	out = callTool(t, h, "qiansi_update_transaction", map[string]any{
		"transaction_id": txRes.ID, "title": "新摘要", "dry_run": false,
	})
	if out.IsError {
		t.Fatalf("update_transaction: %s", out.Content[0].Text)
	}
	tx, err := st.TransactionGet(ctx, txRes.ID)
	if err != nil {
		t.Fatalf("TransactionGet: %v", err)
	}
	if tx.Title != "新摘要" || tx.AmountFen != 12345 || tx.Kind != "loan" || tx.PersonID != pid {
		t.Fatalf("transaction = %+v", tx)
	}

	// 建一场带开销与礼金的往来，只改标题，两者都必须保留。
	out = callTool(t, h, "qiansi_create_event", map[string]any{
		"title": "原往来", "event_date": "2026-11-01", "participant_ids": []any{pid},
		"expense": map[string]any{"amount_fen": 5000},
		"gift":    map[string]any{"amount_fen": 2000, "direction": "in"},
	})
	if out.IsError {
		t.Fatalf("create_event: %s", out.Content[0].Text)
	}
	var evRes struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].Text), &evRes); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	out = callTool(t, h, "qiansi_update_event", map[string]any{
		"event_id": evRes.ID, "title": "新往来", "dry_run": false,
	})
	if out.IsError {
		t.Fatalf("update_event: %s", out.Content[0].Text)
	}
	ev, err := st.EventGet(ctx, evRes.ID)
	if err != nil {
		t.Fatalf("EventGet: %v", err)
	}
	if ev.Title != "新往来" || ev.ExpenseFen != 5000 {
		t.Fatalf("event = %+v", ev)
	}
	if !ev.HasGift || ev.GiftAmountFen != 2000 || ev.GiftDirection != "in" || ev.GiftPersonID != pid {
		t.Fatalf("gift should be preserved: %+v", ev)
	}
	if len(ev.Participants) != 1 || ev.Participants[0].ID != pid {
		t.Fatalf("participants should be preserved: %+v", ev.Participants)
	}
}

func TestTransportGuards(t *testing.T) {
	h, _ := newTestServer(t)

	// GET：无 SSE 推送能力，应 405。
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}

	// 非 JSON Content-Type。
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain status = %d, want 415", rec.Code)
	}

	// 批量请求。
	rec = do(t, h, testToken, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("batch status = %d, want 400", rec.Code)
	}

	// 非法 JSON。
	rec = do(t, h, testToken, `{`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad json status = %d, want 400", rec.Code)
	}

	// 未知协议版本头。
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("MCP-Protocol-Version", "1999-01-01")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad version status = %d, want 400", rec.Code)
	}
}
