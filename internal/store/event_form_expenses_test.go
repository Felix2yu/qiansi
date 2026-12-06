package store

import (
	"context"
	"testing"
)

// 表单开销支持多行明细：晚饭/门票各成一笔，合计进 expense_fen，
// 金钱页手工挂账不受影响。
func TestEventStore_MultiFormExpenses(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	p := evMustPerson(t, s, "小陈")

	e := &Event{Title: "周末出游", EventDate: "2026-12-07"}
	items := []*EventExpense{
		{PersonID: p.ID, AmountFen: 18000, Title: "晚饭", OccurredAt: e.EventDate},
		{PersonID: p.ID, AmountFen: 12000, Title: "门票", OccurredAt: e.EventDate},
	}
	if err := s.EventCreate(ctx, e, []string{p.ID}, items); err != nil {
		t.Fatalf("EventCreate: %v", err)
	}
	got, err := s.EventGet(ctx, e.ID)
	if err != nil {
		t.Fatalf("EventGet: %v", err)
	}
	if len(got.FormExpenses) != 2 {
		t.Fatalf("FormExpenses = %d, want 2: %+v", len(got.FormExpenses), got.FormExpenses)
	}
	if got.FormExpenses[0].Title != "晚饭" || got.FormExpenses[0].AmountFen != 18000 {
		t.Fatalf("第一行不符: %+v", got.FormExpenses[0])
	}
	if got.FormExpenses[1].Title != "门票" || got.FormExpenses[1].AmountFen != 12000 {
		t.Fatalf("第二行不符: %+v", got.FormExpenses[1])
	}
	if got.ExpenseFen != 30000 {
		t.Fatalf("ExpenseFen = %d, want 30000", got.ExpenseFen)
	}
	if got.ExpenseTransactionID != got.FormExpenses[0].ID {
		t.Fatalf("单笔指针应指向第一行: %q vs %q", got.ExpenseTransactionID, got.FormExpenses[0].ID)
	}

	// 改第二行金额、删第一行（带 id 的显式清单）
	dinnerID := got.FormExpenses[0].ID
	ticketID := got.FormExpenses[1].ID
	next := []*EventExpense{
		{ID: ticketID, PersonID: p.ID, AmountFen: 15000, Title: "门票", OccurredAt: e.EventDate},
		{PersonID: p.ID, AmountFen: 5000, Title: "打车", OccurredAt: e.EventDate},
	}
	if err := s.EventUpdate(ctx, e, []string{p.ID}, next); err != nil {
		t.Fatalf("EventUpdate: %v", err)
	}
	got, err = s.EventGet(ctx, e.ID)
	if err != nil {
		t.Fatalf("EventGet(更新后): %v", err)
	}
	if len(got.FormExpenses) != 2 {
		t.Fatalf("更新后 FormExpenses = %d, want 2: %+v", len(got.FormExpenses), got.FormExpenses)
	}
	if got.FormExpenses[0].ID != ticketID || got.FormExpenses[0].AmountFen != 15000 {
		t.Fatalf("保留行未按 id 更新: %+v", got.FormExpenses[0])
	}
	if _, err := s.TransactionGet(ctx, dinnerID); err == nil {
		t.Fatalf("从清单移除的行应被删除")
	}
	if got.FormExpenses[1].ID == dinnerID || got.FormExpenses[1].Title != "打车" {
		t.Fatalf("新建行不符: %+v", got.FormExpenses[1])
	}
	if got.ExpenseFen != 20000 {
		t.Fatalf("更新后 ExpenseFen = %d, want 20000", got.ExpenseFen)
	}

	// 手工挂账在多行保存后仍幸存
	manual := &Transaction{PersonID: p.ID, Kind: "expense", Direction: "out", AmountFen: 700, Title: "手工打车", OccurredAt: "2026-12-07", EventID: e.ID}
	if err := s.TransactionCreate(ctx, manual); err != nil {
		t.Fatalf("TransactionCreate(manual): %v", err)
	}
	if err := s.EventUpdate(ctx, e, []string{p.ID}, got.FormExpenses); err != nil {
		t.Fatalf("EventUpdate(keep): %v", err)
	}
	if after, err := s.TransactionGet(ctx, manual.ID); err != nil || after.AmountFen != 700 {
		t.Fatalf("手工挂账被误伤: %v %+v", err, after)
	}
	// 合计 = 表单 20000 + 手工 700
	got, _ = s.EventGet(ctx, e.ID)
	if got.ExpenseFen != 20700 {
		t.Fatalf("含手工挂账合计 = %d, want 20700", got.ExpenseFen)
	}

	// 清空表单明细：只删认领行
	if err := s.EventUpdate(ctx, e, []string{p.ID}, nil); err != nil {
		t.Fatalf("EventUpdate(clear): %v", err)
	}
	got, _ = s.EventGet(ctx, e.ID)
	if len(got.FormExpenses) != 0 {
		t.Fatalf("清空后 FormExpenses = %d", len(got.FormExpenses))
	}
	if _, err := s.TransactionGet(ctx, manual.ID); err != nil {
		t.Fatalf("清空表单不应删手工挂账: %v", err)
	}
	if got.ExpenseFen != 700 {
		t.Fatalf("清空后合计 = %d, want 700（只剩手工）", got.ExpenseFen)
	}
}
