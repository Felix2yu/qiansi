package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/qiansi/app/internal/store"
)

// ===== events =====

func (a *API) registerEvents(r chi.Router) {
	r.Route("/api/v1/events", func(r chi.Router) {
		r.Get("/", a.eventList)
		r.Get("/{id}", a.eventGet)
		r.Post("/", a.eventCreate)
		r.Put("/{id}", a.eventUpdate)
		r.Delete("/{id}", a.eventDelete)
		// 货殖账单关联：一次往来可以挂多张，单独成组而不是塞进事件体里——
		// 关联/解除是即时生效的独立动作，不该要求把整张表单重新提交一遍。
		r.Post("/{id}/bills", a.eventBillsLink)
		r.Post("/{id}/bills/refresh", a.eventBillsRefresh)
		r.Delete("/{id}/bills/{billID}", a.eventBillsUnlink)
	})
}

func (a *API) eventList(w http.ResponseWriter, r *http.Request) {
	// person_id 按参与人过滤，q 才是标题/摘要/地点关键字，两者互不混淆。
	typeID, err := queryPositiveInt(r, "type_id")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	from, err := queryDate(r, "from")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	to, err := queryDate(r, "to")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	if err := checkDateRange(from, to); err != nil {
		badRequestErr(w, err)
		return
	}
	list, err := a.Store.EventList(r.Context(), store.EventFilter{
		PersonID: r.URL.Query().Get("person_id"),
		Q:        r.URL.Query().Get("q"),
		TypeID:   typeID,
		From:     from,
		To:       to,
		Limit:    parseIntQuery(r, "limit", 50),
		Offset:   parseIntQuery(r, "offset", 0),
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) eventGet(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	e, err := a.Store.EventGet(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeNotFound(w, "往来")
			return
		}
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, e)
}

func (a *API) eventCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		store.Event
		ParticipantIDs []string `json:"participant_ids"`
		// Expenses 多行开销明细。指针区分「没传」与「传了空数组（清空）」。
		// 未传时回落到单笔 expense_fen（旧客户端）。
		Expenses *[]expenseLine `json:"expenses"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(body.Event.Title) == "" {
		writeErr(w, 400, "title required")
		return
	}
	if body.Event.EventDate == "" {
		writeErr(w, 400, "event_date required")
		return
	}
	d, err := normDate("event_date", body.Event.EventDate)
	if err != nil {
		badRequestErr(w, err)
		return
	}
	body.Event.EventDate = d
	// 地点：locations 为准，location 存拼接串供搜索/兼容
	body.Event.Locations = cleanStrings(body.Event.Locations)
	if len(body.Event.Locations) > 0 {
		body.Event.Location = strings.Join(body.Event.Locations, " · ")
	}
	expenses, err := eventExpenseLines(&body.Event, body.ParticipantIDs, body.Expenses)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := prepareEventGift(&body.Event, body.ParticipantIDs); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.EventCreate(r.Context(), &body.Event, body.ParticipantIDs, expenses); err != nil {
		writeStoreErr(w, err)
		return
	}
	// 回读一次：expense_fen / form_expenses 是投影，新建结构体上还没有合计
	if full, err := a.Store.EventGet(r.Context(), body.Event.ID); err == nil {
		writeJSON(w, 200, full)
		return
	}
	writeJSON(w, 200, body.Event)
}

// expenseLine 是请求体里的一行开销明细（金额单位：分）。
type expenseLine struct {
	ID         string `json:"id,omitempty"`
	Title      string `json:"title,omitempty"`
	AmountFen  int    `json:"amount_fen"`
	PersonID   string `json:"person_id,omitempty"`
	OccurredAt string `json:"occurred_at,omitempty"`
}

func cleanStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// eventExpenseLines 把请求里的开销翻译成要落账的明细列表。
//
// expenses 指针非 nil：以数组为准（空数组＝清空表单开销）。
// expenses 为 nil：回落到旧的单笔 expense_fen / expense_person_id。
// 返回 nil 表示「这一场没有表单开销」，store 会在事务里清掉认领行。
func eventExpenseLines(e *store.Event, participantIDs []string, expenses *[]expenseLine) ([]*store.EventExpense, error) {
	if expenses == nil {
		if e.ExpenseFen <= 0 {
			return nil, nil
		}
		person := e.ExpensePersonID
		if person == "" && len(participantIDs) > 0 {
			person = participantIDs[0]
		}
		if person == "" {
			return nil, errors.New("记录开销需要至少一位参与人（或指定开销归属人）")
		}
		return []*store.EventExpense{{
			PersonID:   person,
			AmountFen:  e.ExpenseFen,
			Title:      e.Title,
			OccurredAt: e.EventDate,
		}}, nil
	}
	if len(*expenses) == 0 {
		return nil, nil
	}
	out := make([]*store.EventExpense, 0, len(*expenses))
	for i, line := range *expenses {
		if line.AmountFen <= 0 {
			return nil, fmt.Errorf("expenses[%d].amount_fen 必须大于 0", i)
		}
		person := line.PersonID
		if person == "" && len(participantIDs) > 0 {
			person = participantIDs[0]
		}
		if person == "" {
			return nil, fmt.Errorf("expenses[%d] 记录开销需要至少一位参与人（或指定 person_id）", i)
		}
		occurred := line.OccurredAt
		if occurred == "" {
			occurred = e.EventDate
		}
		title := line.Title
		if title == "" {
			title = e.Title
		}
		out = append(out, &store.EventExpense{
			ID:         line.ID,
			PersonID:   person,
			AmountFen:  line.AmountFen,
			Title:      title,
			OccurredAt: occurred,
		})
	}
	return out, nil
}

// hasExpenseAmount 判断这批明细里有没有要落账的金额（账单权威冲突检查用）。
func hasExpenseAmount(expenses []*store.EventExpense) bool {
	for _, ex := range expenses {
		if ex != nil && ex.AmountFen > 0 {
			return true
		}
	}
	return false
}

// prepareEventGift 把事件表单上的礼金翻译成要落账的那笔往来（N2）。
// 金额为空/0 表示「这一场没有礼金」，store 会在同一事务里清掉原有那笔。
// 归属人沿用开销的约定：没指定就用首位参与人，一个人都没有就不该凭空记一笔账。
func prepareEventGift(e *store.Event, participantIDs []string) error {
	if e.GiftAmountFen == 0 {
		e.GiftDirection = ""
		e.GiftPersonID = ""
		return nil
	}
	if e.GiftAmountFen < 0 {
		return errors.New("gift_amount_fen 不能为负")
	}
	if err := oneOf("gift_direction", e.GiftDirection, "out", "in"); err != nil {
		return err
	}
	if e.GiftDirection == "" {
		e.GiftDirection = "out"
	}
	if e.GiftPersonID == "" && len(participantIDs) > 0 {
		e.GiftPersonID = participantIDs[0]
	}
	if e.GiftPersonID == "" {
		return errors.New("记录礼金需要至少一位参与人（或指定礼金归属人）")
	}
	return nil
}

func (a *API) eventUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		store.Event
		ParticipantIDs []string `json:"participant_ids"`
		// Expenses 指针：未传＝沿用旧 expense_fen 语义；传空数组＝清空；传列表＝整体替换
		Expenses *[]expenseLine `json:"expenses"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	body.Event.ID = id
	if strings.TrimSpace(body.Event.Title) == "" {
		writeErr(w, 400, "title required")
		return
	}
	if body.Event.EventDate == "" {
		writeErr(w, 400, "event_date required")
		return
	}
	d, err := normDate("event_date", body.Event.EventDate)
	if err != nil {
		badRequestErr(w, err)
		return
	}
	body.Event.EventDate = d
	body.Event.Locations = cleanStrings(body.Event.Locations)
	if len(body.Event.Locations) > 0 {
		body.Event.Location = strings.Join(body.Event.Locations, " · ")
	}
	expenses, err := eventExpenseLines(&body.Event, body.ParticipantIDs, body.Expenses)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// 有货殖账单时手填开销一律不认：账单是权威，两边同时写会让同一笔钱算两次。
	// 前端已把输入区置为只读，这里拦的是绕过界面的调用（脚本、旧版本页面）。
	if hasExpenseAmount(expenses) {
		has, err := a.Store.EventHasBills(r.Context(), id)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		if has {
			writeErr(w, 409, "该往来已关联货殖账单，开销按账单汇总；要手填请先解除关联")
			return
		}
	}
	if err := prepareEventGift(&body.Event, body.ParticipantIDs); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.EventUpdate(r.Context(), &body.Event, body.ParticipantIDs, expenses); err != nil {
		writeStoreErr(w, err)
		return
	}
	if full, err := a.Store.EventGet(r.Context(), id); err == nil {
		writeJSON(w, 200, full)
		return
	}
	writeJSON(w, 200, body.Event)
}

func (a *API) eventDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := a.Store.EventDelete(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}

// ===== memos =====

func (a *API) registerMemos(r chi.Router) {
	r.Route("/api/v1/memos", func(r chi.Router) {
		r.Get("/", a.memoList)
		r.Post("/", a.memoCreate)
		r.Put("/{id}", a.memoUpdate)
		r.Delete("/{id}", a.memoDelete)
	})
}

func (a *API) memoList(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.MemoList(r.Context(),
		r.URL.Query().Get("person_id"),
		r.URL.Query().Get("promises_only") == "1",
		parseIntQuery(r, "limit", 50), parseIntQuery(r, "offset", 0))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) memoCreate(w http.ResponseWriter, r *http.Request) {
	var m store.Memo
	if err := decode(r, &m); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if m.SaidAt == "" {
		writeErr(w, 400, "said_at required")
		return
	}
	if err := validateMemo(&m); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.MemoCreate(r.Context(), &m); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (a *API) memoUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var m store.Memo
	if err := decode(r, &m); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	m.ID = id
	if m.SaidAt == "" {
		writeErr(w, 400, "said_at required")
		return
	}
	if err := validateMemo(&m); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.MemoUpdate(r.Context(), &m); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (a *API) memoDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := a.Store.MemoDelete(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}

// ===== transactions / repayments =====

func (a *API) registerTransactions(r chi.Router) {
	r.Route("/api/v1/transactions", func(r chi.Router) {
		r.Get("/", a.txList)
		r.Get("/{id}", a.txGet)
		r.Post("/", a.txCreate)
		r.Put("/{id}", a.txUpdate)
		r.Delete("/{id}", a.txDelete)
		r.Post("/{id}/repayments", a.repaymentCreate)
		r.Get("/{id}/repayments", a.repaymentsList)
		r.Delete("/{id}/repayments/{rid}", a.repaymentDelete)
	})
}

func (a *API) txList(w http.ResponseWriter, r *http.Request) {
	kind, err := queryEnum(r, "kind", "loan", "gift", "expense", "other")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	settled, err := queryBool(r, "settled")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	from, err := queryDate(r, "from")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	to, err := queryDate(r, "to")
	if err != nil {
		badRequestErr(w, err)
		return
	}
	if err := checkDateRange(from, to); err != nil {
		badRequestErr(w, err)
		return
	}
	list, err := a.Store.TransactionList(r.Context(), store.TxFilter{
		PersonID: r.URL.Query().Get("person_id"),
		Kind:     kind,
		Settled:  settled,
		From:     from,
		To:       to,
		Limit:    parseIntQuery(r, "limit", 50),
		Offset:   parseIntQuery(r, "offset", 0),
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) txGet(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	t, err := a.Store.TransactionGet(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeNotFound(w, "账目")
			return
		}
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, t)
}

// normalizeTx 收口「欠账」的语义：只有借还（loan）才有未结清这回事。
//
// 礼物/花销/其它是一笔了结的支出，前端不再给出「已结清」勾选，这里直接置位，
// 免得一条勾漏的礼物被算进首页的「我借出（未还）」并生成「某人待还 ¥N」的建议。
// kind 为空按「其它」处理，否则会留下既不是借还、又没有结清语义的死角数据。
func normalizeTx(t *store.Transaction) {
	if t.Kind == "" {
		t.Kind = "other"
	}
	if t.Kind != "loan" {
		t.Settled = true
	}
}

func (a *API) txCreate(w http.ResponseWriter, r *http.Request) {
	var t store.Transaction
	if err := decode(r, &t); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if t.OccurredAt == "" {
		writeErr(w, 400, "occurred_at required")
		return
	}
	normalizeTx(&t)
	if err := validateTx(&t); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.TransactionCreate(r.Context(), &t); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, t)
}

func (a *API) txUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	// 编辑前的版本：改本金会改变「本金 − 已还」的算术结果，
	// 结清标记是否因此失真要拿它对照（见 resyncSettledAfterEdit）。
	before, err := a.Store.TransactionGet(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	var t store.Transaction
	if err := decode(r, &t); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	t.ID = id
	if t.OccurredAt == "" {
		writeErr(w, 400, "occurred_at required")
		return
	}
	normalizeTx(&t)
	if err := validateTx(&t); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.TransactionUpdate(r.Context(), &t); err != nil {
		writeStoreErr(w, err)
		return
	}
	a.resyncSettledAfterEdit(r.Context(), before, &t)
	writeJSON(w, 200, t)
}

func (a *API) txDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := a.Store.TransactionDelete(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *API) repaymentCreate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var rp store.Repayment
	if err := decode(r, &rp); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rp.TransactionID = id
	if rp.OccurredAt == "" {
		rp.OccurredAt = nowLocalStamp()[:10]
	}
	if err := positiveFen("amount_fen", rp.AmountFen); err != nil {
		badRequestErr(w, err)
		return
	}
	d, err := normDate("occurred_at", rp.OccurredAt)
	if err != nil {
		badRequestErr(w, err)
		return
	}
	rp.OccurredAt = d
	// 还款只对借还有意义：礼物/花销提交即结清（normalizeTx 的口径），
	// 给它们记还款会把「已结清」的账翻成未结清，界面自相矛盾。
	// 交易不存在时 TransactionGet 回 ErrNoRows → 404。
	t, err := a.Store.TransactionGet(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if t == nil || t.Kind != "loan" {
		writeErr(w, 400, "只有借还账目可以登记还款")
		return
	}
	// 还超了必须拦在外面：resyncSettled 只按「本金 - 已还 ≤ 0」打已结清标记，
	// 超付部分既不进任何合计也没有去处，用户看到的是「明明多还了，余额却是 0」。
	if t.RepaidFen+rp.AmountFen > t.AmountFen {
		writeErr(w, 400, fmt.Sprintf("还款总额不能超过本金（还可还 ¥%s）", fenToYuan(t.AmountFen-t.RepaidFen)))
		return
	}
	if err := a.Store.RepaymentCreate(r.Context(), &rp); err != nil {
		// 并发还款挤过前面校验时，原子 INSERT 兜底拦下，按同一文案报 400
		if errors.Is(err, store.ErrRepayOverpay) {
			t2, _ := a.Store.TransactionGet(r.Context(), id)
			remain := 0
			if t2 != nil {
				remain = t2.AmountFen - t2.RepaidFen
			}
			writeErr(w, 400, fmt.Sprintf("还款总额不能超过本金（还可还 ¥%s）", fenToYuan(remain)))
			return
		}
		writeStoreErr(w, err)
		return
	}
	// 还款后自动校正结清状态，还完即结清、删掉还款则回到未结清
	if err := a.resyncSettled(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, rp)
}

// nowLocalStamp 返回本地时间戳（不带时区后缀），与 due_at/occurred_at 的口径一致。
func nowLocalStamp() string {
	return time.Now().Format("2006-01-02T15:04:05")
}

func (a *API) repaymentsList(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	list, err := a.Store.RepaymentsOf(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) repaymentDelete(w http.ResponseWriter, r *http.Request) {
	rid := chi.URLParam(r, "rid")
	if err := a.Store.RepaymentDelete(r.Context(), rid); err != nil {
		writeStoreErr(w, err)
		return
	}
	// 删掉一笔还款后重新计算结清状态，避免出现「已结清但仍有欠款」
	if err := a.resyncSettled(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}

// resyncSettled 按「本金 - 已还」自动校正交易的结清标记。
// 只校正借还：非借还的账提交即 settled=true（normalizeTx），
// 无差别校正会把一笔部分还款的礼物翻成「未结清」。
func (a *API) resyncSettled(ctx context.Context, txID string) error {
	if txID == "" {
		return nil
	}
	t, err := a.Store.TransactionGet(ctx, txID)
	if err != nil || t == nil {
		return nil
	}
	if t.Kind != "loan" {
		return nil
	}
	remaining := t.AmountFen - t.RepaidFen
	settled := remaining <= 0
	if settled == t.Settled {
		return nil
	}
	t.Settled = settled
	if settled {
		t.SettledAt = nowLocalStamp()
	} else {
		t.SettledAt = ""
	}
	return a.Store.TransactionUpdate(ctx, t)
}

// resyncSettledAfterEdit 校正编辑后的结清标记（口径同 resyncSettled）。
//
// 改本金会改变「本金 − 已还」的算术：借 1000 已还清后把本金改成 2000，
// 这笔账会带着 settled=1 从统计与建议里凭空消失。只沿两个必然方向校正：
//   - 已还清（remaining ≤ 0）必须结清；
//   - 「已结清却有余额」只在编辑前它与算术一致（是还款自动结清的）时才翻开——
//     用户手勾的「这笔不用还了」要保留，不能一保存就被翻回去。
func (a *API) resyncSettledAfterEdit(ctx context.Context, before, after *store.Transaction) {
	if after == nil || after.Kind != "loan" {
		return
	}
	remaining := after.AmountFen - before.RepaidFen
	correct := false
	switch {
	case remaining <= 0 && !after.Settled:
		after.Settled = true
		after.SettledAt = nowLocalStamp()
		correct = true
	case remaining > 0 && after.Settled &&
		before.Settled && before.AmountFen-before.RepaidFen <= 0:
		after.Settled = false
		after.SettledAt = ""
		correct = true
	}
	if !correct {
		return
	}
	if err := a.Store.TransactionUpdate(ctx, after); err != nil {
		// 主更新已成功，校正失败只损失这一步的口径收敛，不把整次编辑判为失败
		log.Printf("[api] 结清标记校正失败 tx=%s: %v", after.ID, err)
	}
}

// ===== anniversaries =====

func (a *API) registerAnniversaries(r chi.Router) {
	r.Route("/api/v1/anniversaries", func(r chi.Router) {
		r.Get("/", a.annivList)
		r.Post("/", a.annivCreate)
		r.Put("/{id}", a.annivUpdate)
		r.Delete("/{id}", a.annivDelete)
	})
}

func (a *API) annivList(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.AnniversaryList(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) annivCreate(w http.ResponseWriter, r *http.Request) {
	var a2 store.Anniversary
	if err := decode(r, &a2); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if a2.Date == "" || a2.Title == "" {
		writeErr(w, 400, "title and date required")
		return
	}
	if err := validateAnniv(&a2); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.AnniversaryCreate(r.Context(), &a2); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, a2)
}

func (a *API) annivUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var a2 store.Anniversary
	if err := decode(r, &a2); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	a2.ID = id
	if a2.Date == "" || a2.Title == "" {
		writeErr(w, 400, "title and date required")
		return
	}
	if err := validateAnniv(&a2); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.AnniversaryUpdate(r.Context(), &a2); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, a2)
}

func (a *API) annivDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := a.Store.AnniversaryDelete(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}

// ===== reminders =====

func (a *API) registerReminders(r chi.Router) {
	r.Route("/api/v1/reminders", func(r chi.Router) {
		r.Get("/", a.reminderList)
		r.Get("/upcoming", a.upcoming)
		r.Post("/", a.reminderCreate)
		r.Put("/{id}", a.reminderUpdate)
		r.Delete("/{id}", a.reminderDelete)
		r.Post("/{id}/done", a.reminderDone)
	})
}

// reminderList 待办页列表。
//
// 除了 reminders 表里的行，还把纪念日、承诺与联系节奏派生出的待办一并列出：页面标题一直写着
// 「自定义 & 自动生成」，但过去只查表，派生项只在今日页露面，用户在待办页看到的
// 偏偏是空表。派生项不在表里，分页只能在合并排序之后切，所以表里的行先取全。
func (a *API) reminderList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := r.URL.Query().Get("status")
	limit := parseIntQuery(r, "limit", 50)
	offset := parseIntQuery(r, "offset", 0)
	list, err := a.Store.ReminderList(ctx, status, 0, 0)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if status == "" || status == "pending" {
		if annivs, err := a.Store.AnniversaryUpcoming(ctx, 0); err == nil {
			list = append(list, annivs...)
		}
		if promises, err := a.Store.PromiseUpcoming(ctx, 0); err == nil {
			list = append(list, promises...)
		}
		if contacts, err := a.Store.ContactUpcoming(ctx); err == nil {
			list = append(list, contacts...)
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].DueAt < list[j].DueAt })
	}
	if limit > 0 {
		if offset >= len(list) {
			list = []*store.Reminder{}
		} else {
			end := offset + limit
			if end > len(list) {
				end = len(list)
			}
			list = list[offset:end]
		}
	}
	writeJSON(w, 200, list)
}

func (a *API) upcoming(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.ReminderUpcoming(r.Context(), parseIntQuery(r, "days", 30))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) reminderCreate(w http.ResponseWriter, r *http.Request) {
	var rm store.Reminder
	if err := decode(r, &rm); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(rm.Title) == "" {
		writeErr(w, 400, "title required")
		return
	}
	if strings.TrimSpace(rm.DueAt) == "" {
		writeErr(w, 400, "due_at required")
		return
	}
	if err := validateReminder(&rm); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.ReminderCreate(r.Context(), &rm); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, rm)
}

// derivedReminder 判断 id 是不是派生待办的合成串（纪念日 / 承诺 / 联系节奏）。
//
// 这类行不在 reminders 表里：UPDATE/DELETE 会静默影响 0 行并回成功，
// 用户以为改掉了，刷新后又原样出现，所以除了「完成」都要挡回去。
func derivedReminder(id string) bool {
	return strings.HasPrefix(id, "anniv:") || strings.HasPrefix(id, "promise:") || strings.HasPrefix(id, "contact:")
}

func (a *API) reminderUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if derivedReminder(id) {
		writeErr(w, 400, "这条是自动生成的待办，改不了；要改请回到它的来源（纪念日 / 承诺 / 联系节奏）")
		return
	}
	var rm store.Reminder
	if err := decode(r, &rm); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rm.ID = id
	if strings.TrimSpace(rm.Title) == "" {
		writeErr(w, 400, "title required")
		return
	}
	if strings.TrimSpace(rm.DueAt) == "" {
		writeErr(w, 400, "due_at required")
		return
	}
	if err := validateReminder(&rm); err != nil {
		badRequestErr(w, err)
		return
	}
	if err := a.Store.ReminderUpdate(r.Context(), &rm); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, 200, rm)
}

func (a *API) reminderDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if derivedReminder(id) {
		writeErr(w, 400, "这条是自动生成的待办，删不掉；勾掉它才算完成")
		return
	}
	if err := a.Store.ReminderDelete(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}

// reminderDone 完成一条待办。
//
// 纪念日衍生待办的 id 是合成串 "anniv:<anniversary_id>:<date>:<offset>"，
// 它们并不存在于 reminders 表，走 UPDATE 会静默影响 0 行并返回 204，
// 用户以为已完成，刷新后又原样出现。这里单独落一条 dismiss 记录。
// 承诺衍生待办（"promise:<memo_id>"）同理，但语义更实：完成 = 承诺兑现。
func (a *API) reminderDone(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.HasPrefix(id, "anniv:") {
		rest := strings.TrimPrefix(id, "anniv:")
		annivID, occurrence, ok := strings.Cut(rest, ":")
		if !ok || annivID == "" || occurrence == "" {
			writeErr(w, 400, "bad anniversary reminder id")
			return
		}
		if err := a.Store.AnniversaryDismiss(r.Context(), annivID, occurrence); err != nil {
			writeStoreErr(w, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	if strings.HasPrefix(id, "promise:") {
		memoID := strings.TrimPrefix(id, "promise:")
		if memoID == "" {
			writeErr(w, 400, "bad promise reminder id")
			return
		}
		if err := a.Store.MemoFulfill(r.Context(), memoID); err != nil {
			writeStoreErr(w, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	// 联系节奏派生待办（"contact:<person_id>"）：勾掉 = 「联系过了，只是没记进来」，
	// 记一次打卡把锚点前移，而不是在 reminders 表里凭空改一行状态。
	if strings.HasPrefix(id, "contact:") {
		personID := strings.TrimPrefix(id, "contact:")
		if personID == "" {
			writeErr(w, 400, "bad contact reminder id")
			return
		}
		if err := a.Store.ContactCheckin(r.Context(), personID); err != nil {
			writeStoreErr(w, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	if err := a.Store.ReminderDone(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(204)
}
