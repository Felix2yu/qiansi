package mcp

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"reflect"
	"strings"

	"github.com/qiansi/app/internal/store"
)

// ===== 修改 / 删除工具 =====
//
// 这两类工具默认 dry_run=true：第一次调用只读取目标、计算差异并返回预览，
// 不写任何数据；模型把预览交给用户确认后，再以 dry_run=false 调用一次才落库。
// 普通新增（qiansi_create_* / qiansi_add_memo / checkin）不走这套流程。
//
// 之所以放在工具参数里而不是服务端会话里：MCP 端点是无状态的，客户端重启、
// 多副本部署都不该让「确认」丢失或串到别人的请求上。

func mutateTools() []toolDef {
	return []toolDef{
		{
			name: "qiansi_update_person",
			description: "修改联系人字段（会写入数据）。默认 dry_run=true，只返回 before/after 差异预览；" +
				"把预览给用户确认后，再传 dry_run=false 执行。只改传入的字段，未传的保持不变。",
			schema: objectSchema(map[string]any{
				"person_id":         stringProp("联系人 id，必填"),
				"name":              stringProp("姓名"),
				"nickname":          stringProp("昵称"),
				"gender":            enumProp("性别：M 男 / F 女"),
				"phone":             stringProp("电话"),
				"wechat":            stringProp("微信号"),
				"birthday":          stringProp("生日 YYYY-MM-DD"),
				"birthday_is_lunar": boolProp("生日是否农历"),
				"location":          stringProp("所在地"),
				"notes":             stringProp("备注"),
				"grade":             intProp("亲密度 0-5", 0, 5),
				"category_ids":      intArrayProp("圈子 id 列表（整体替换）"),
				"archived":          boolProp("是否归档"),
				"allow_duplicate":   boolProp("确认改完不会与现有联系人重复时传 true"),
				"dry_run":           boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "person_id"),
			write:       true,
			idempotent:  true,
			destructive: false,
			run:         toolUpdatePerson,
		},
		{
			name: "qiansi_delete_person",
			description: "删除联系人（会写入数据）。牵丝是软删除：移入回收站，可在网页端恢复。" +
				"默认 dry_run=true 只预览；确认后传 dry_run=false 执行。",
			schema: objectSchema(map[string]any{
				"person_id": stringProp("联系人 id，必填"),
				"dry_run":   boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "person_id"),
			write:       true,
			idempotent:  true,
			destructive: true,
			run:         toolDeletePerson,
		},
		{
			name: "qiansi_update_event",
			description: "修改一场往来（会写入数据）。默认 dry_run=true 只预览；确认后传 dry_run=false 执行。" +
				"未传 expense/expenses 时保留原有开销明细与礼金；显式传 null（或 expenses 空数组）表示清除。",
			schema: objectSchema(map[string]any{
				"event_id":        stringProp("往来 id，必填"),
				"title":           stringProp("标题"),
				"event_date":      stringProp("发生日期 YYYY-MM-DD"),
				"type_id":         intProp("事件类型 id", 0, 0),
				"locations":       stringArrayProp("地点列表（整体替换）"),
				"summary":         stringProp("摘要"),
				"participant_ids": stringArrayProp("参与人 id 列表（整体替换）"),
				"expenses": arrayProp("开销明细列表（整体替换；不传保留，null/[] 清除）。每项可带 id 更新已有行", map[string]any{
					"id":           stringProp("已有表单开销的 id，更新该行；省略则新建"),
					"person_id":    stringProp("开销归属人"),
					"amount_fen":   intProp("金额（分），必须大于 0", 1, 0),
					"title":        stringProp("摘要"),
					"occurred_at":  stringProp("发生日期 YYYY-MM-DD"),
				}),
				"expense": objectProp("单笔开销（兼容旧参数）；不传保留，null 清除", map[string]any{
					"person_id":   stringProp("开销归属人"),
					"amount_fen":  intProp("金额（分），必须大于 0", 1, 0),
					"title":       stringProp("摘要"),
					"occurred_at": stringProp("发生日期 YYYY-MM-DD"),
				}),
				"gift": objectProp("礼金；不传保留原值，传 null 清除", map[string]any{
					"person_id":  stringProp("礼金归属人"),
					"amount_fen": intProp("金额（分），必须大于 0", 1, 0),
					"direction":  enumProp("方向：in 我收到 / out 我支出", "in", "out"),
				}),
				"dry_run": boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "event_id"),
			write:       true,
			idempotent:  true,
			destructive: false,
			run:         toolUpdateEvent,
		},
		{
			name: "qiansi_delete_event",
			description: "删除一场往来（会写入数据）。软删除，可在网页端回收站恢复；关联的账目不会一起删除。" +
				"默认 dry_run=true 只预览；确认后传 dry_run=false 执行。",
			schema: objectSchema(map[string]any{
				"event_id": stringProp("往来 id，必填"),
				"dry_run":  boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "event_id"),
			write:       true,
			idempotent:  true,
			destructive: true,
			run:         toolDeleteEvent,
		},
		{
			name: "qiansi_update_transaction",
			description: "修改一笔金钱往来（会写入数据）。金额单位是「分」。" +
				"默认 dry_run=true 只预览；确认后传 dry_run=false 执行。只改传入的字段。",
			schema: objectSchema(map[string]any{
				"transaction_id": stringProp("账目 id，必填"),
				"person_id":      stringProp("改挂到另一位联系人"),
				"kind":           enumProp("类型：gift / loan / expense / other"),
				"direction":      enumProp("方向：in 我收到 / out 我支出"),
				"amount_fen":     intProp("金额（分），必须大于 0", 1, 0),
				"title":          stringProp("摘要"),
				"occurred_at":    stringProp("发生日期 YYYY-MM-DD"),
				"due_date":       stringProp("约定归还日期 YYYY-MM-DD"),
				"settled":        boolProp("是否已结清（仅 loan 有意义）"),
				"event_id":       stringProp("关联的往来 id；传空串解除关联"),
				"dry_run":        boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "transaction_id"),
			write:       true,
			idempotent:  true,
			destructive: false,
			run:         toolUpdateTransaction,
		},
		{
			name: "qiansi_delete_transaction",
			description: "删除一笔金钱往来（会写入数据）。软删除，可在网页端回收站恢复。" +
				"默认 dry_run=true 只预览；确认后传 dry_run=false 执行。",
			schema: objectSchema(map[string]any{
				"transaction_id": stringProp("账目 id，必填"),
				"dry_run":        boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "transaction_id"),
			write:       true,
			idempotent:  true,
			destructive: true,
			run:         toolDeleteTransaction,
		},
		{
			name: "qiansi_update_memo",
			description: "修改一条对话/承诺（会写入数据）。默认 dry_run=true 只预览；" +
				"确认后传 dry_run=false 执行。只改传入的字段。",
			schema: objectSchema(map[string]any{
				"memo_id":    stringProp("对话 id，必填"),
				"content":    stringProp("内容"),
				"person_id":  stringProp("改挂到另一位联系人；传空串表示无归属"),
				"speaker":    enumProp("谁说的：me / other"),
				"said_at":    stringProp("发生时间"),
				"is_promise": boolProp("是否承诺"),
				"due_date":   stringProp("承诺截止日期 YYYY-MM-DD；传空串清除"),
				"status":     enumProp("状态：open / fulfilled / broken"),
				"dry_run":    boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "memo_id"),
			write:       true,
			idempotent:  true,
			destructive: false,
			run:         toolUpdateMemo,
		},
		{
			name: "qiansi_delete_memo",
			description: "删除一条对话/承诺（会写入数据）。软删除，可在网页端回收站恢复。" +
				"默认 dry_run=true 只预览；确认后传 dry_run=false 执行。",
			schema: objectSchema(map[string]any{
				"memo_id": stringProp("对话 id，必填"),
				"dry_run": boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "memo_id"),
			write:       true,
			idempotent:  true,
			destructive: true,
			run:         toolDeleteMemo,
		},
		{
			name: "qiansi_update_reminder",
			description: "修改一条自定义提醒（会写入数据）。默认 dry_run=true 只预览；" +
				"确认后传 dry_run=false 执行。只改传入的字段。",
			schema: objectSchema(map[string]any{
				"reminder_id": stringProp("提醒 id，必填"),
				"title":       stringProp("标题"),
				"due_at":      stringProp("到期时间 YYYY-MM-DD 或带 T 的时间"),
				"person_id":   stringProp("关联联系人 id；传空串解除关联"),
				"ref_type":    stringProp("来源类型"),
				"status":      enumProp("状态：pending / done"),
				"dry_run":     boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "reminder_id"),
			write:       true,
			idempotent:  true,
			destructive: false,
			run:         toolUpdateReminder,
		},
		{
			name: "qiansi_delete_reminder",
			description: "删除一条自定义提醒（会写入数据）。软删除，可在网页端回收站恢复。" +
				"默认 dry_run=true 只预览；确认后传 dry_run=false 执行。",
			schema: objectSchema(map[string]any{
				"reminder_id": stringProp("提醒 id，必填"),
				"dry_run":     boolProp("默认 true：只预览；确认后传 false 执行"),
			}, "reminder_id"),
			write:       true,
			idempotent:  true,
			destructive: true,
			run:         toolDeleteReminder,
		},
	}
}

// ===== 修改实现 =====

func toolUpdatePerson(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "person_id")
	if id == "" {
		return nil, badInput("person_id 必填")
	}
	cur, err := st.PersonGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("person_id 对应的联系人不存在")
		}
		return nil, storeErr(err)
	}

	before := *cur
	p := *cur
	// 未传 category_ids 时保留现有圈子；PersonUpdate 是整行覆盖，漏传会被清空。
	if hasArg(args, "category_ids") {
		p.CategoryIDs = asIntSlice(args, "category_ids")
	} else {
		p.CategoryIDs = categoryIDsOf(cur.Categories)
	}
	if hasArg(args, "name") {
		p.Name = asString(args, "name")
	}
	if hasArg(args, "nickname") {
		p.Nickname = asString(args, "nickname")
	}
	if hasArg(args, "gender") {
		g, err := normGender(asString(args, "gender"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		p.Gender = g
	}
	if hasArg(args, "phone") {
		p.Phone = asString(args, "phone")
	}
	if hasArg(args, "wechat") {
		p.Wechat = asString(args, "wechat")
	}
	if hasArg(args, "location") {
		p.Location = asString(args, "location")
	}
	if hasArg(args, "notes") {
		p.Notes = asString(args, "notes")
	}
	if hasArg(args, "birthday") {
		b, err := normDate("birthday", asString(args, "birthday"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		p.Birthday = b
	}
	if hasArg(args, "birthday_is_lunar") {
		p.BirthdayIsLunar = asBool(args, "birthday_is_lunar")
	}
	if hasArg(args, "grade") {
		g := asInt(args, "grade", p.Grade)
		if g < 0 || g > 5 {
			return nil, badInput("grade 只能是 0-5")
		}
		p.Grade = g
	}
	if hasArg(args, "archived") {
		p.Archived = asBool(args, "archived")
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, badInput("name 不能为空")
	}

	if hasArg(args, "name") || hasArg(args, "phone") || hasArg(args, "wechat") {
		dups, err := st.PersonDuplicates(ctx, p.Name, p.Phone, p.Wechat, p.ID)
		if err != nil {
			return nil, storeErr(err)
		}
		if len(dups) > 0 && !asBool(args, "allow_duplicate") {
			return nil, badInput("修改后疑似与现有联系人重复：%s。确认无碍请传 allow_duplicate=true",
				formatDuplicates(dups))
		}
	}

	changes := map[string]any{}
	diffSet(changes, "name", before.Name, p.Name)
	diffSet(changes, "nickname", before.Nickname, p.Nickname)
	diffSet(changes, "gender", before.Gender, p.Gender)
	diffSet(changes, "phone", before.Phone, p.Phone)
	diffSet(changes, "wechat", before.Wechat, p.Wechat)
	diffSet(changes, "birthday", before.Birthday, p.Birthday)
	diffSet(changes, "birthday_is_lunar", before.BirthdayIsLunar, p.BirthdayIsLunar)
	diffSet(changes, "location", before.Location, p.Location)
	diffSet(changes, "notes", before.Notes, p.Notes)
	diffSet(changes, "grade", before.Grade, p.Grade)
	diffSet(changes, "archived", before.Archived, p.Archived)
	diffInts(changes, "category_ids", categoryIDsOf(before.Categories), p.CategoryIDs)

	if len(changes) == 0 {
		return noChanges("update_person", args), nil
	}
	if dryRun(args) {
		return preview("update_person", "qiansi_update_person",
			map[string]any{"id": cur.ID, "name": cur.Name}, changes), nil
	}

	if err := st.PersonUpdate(ctx, &p); err != nil {
		return nil, storeErr(err)
	}
	result := map[string]any{"dry_run": false, "action": "update_person", "person": p, "changes": changes}
	if err := st.SyncBirthdayAnniversary(ctx, &p); err != nil {
		log.Printf("[mcp] sync birthday anniversary for %s: %v", p.ID, err)
		result["warning"] = "联系人已保存，但生日纪念日同步失败，请在网页端检查生日设置"
	}
	return result, nil
}

func toolUpdateEvent(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "event_id")
	if id == "" {
		return nil, badInput("event_id 必填")
	}
	cur, err := st.EventGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("event_id 对应的往来不存在")
		}
		return nil, storeErr(err)
	}

	next := *cur
	var participantIDs []string
	if hasArg(args, "participant_ids") {
		participantIDs = cleanStrings(asStringSlice(args, "participant_ids"))
	} else {
		for _, p := range cur.Participants {
			participantIDs = append(participantIDs, p.ID)
		}
	}
	if hasArg(args, "title") {
		next.Title = asString(args, "title")
	}
	if hasArg(args, "event_date") {
		d, err := normDate("event_date", asString(args, "event_date"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		next.EventDate = d
	}
	if hasArg(args, "type_id") {
		if tid := asInt(args, "type_id", 0); tid > 0 {
			next.TypeID = &tid
		} else {
			next.TypeID = nil
		}
	}
	if hasArg(args, "locations") {
		next.Locations = cleanStrings(asStringSlice(args, "locations"))
		next.Location = strings.Join(next.Locations, " · ")
	}
	if hasArg(args, "summary") {
		next.Summary = asString(args, "summary")
	}
	if strings.TrimSpace(next.Title) == "" {
		return nil, badInput("title 不能为空")
	}
	if next.EventDate == "" {
		return nil, badInput("event_date 不能为空")
	}

	// 未传 expense/expenses 时保留表单认领的开销明细；显式 null/空数组表示清除。
	existingExpenses := eventExpensesOf(cur)
	expenses := existingExpenses
	if hasArg(args, "expenses") {
		raw := args["expenses"]
		if raw == nil {
			expenses = nil
		} else {
			arr, ok := raw.([]any)
			if !ok {
				return nil, badInput("expenses 必须是数组或 null")
			}
			if len(arr) == 0 {
				expenses = nil
			} else {
				parsed := make([]*store.EventExpense, 0, len(arr))
				for i, item := range arr {
					m, ok := item.(map[string]any)
					if !ok {
						return nil, badInput("expenses[%d] 必须是对象", i)
					}
					ex, err := parseEventExpense(ctx, st, m, participantIDs, next.EventDate, next.Title)
					if err != nil {
						return nil, err
					}
					ex.ID = asString(m, "id")
					parsed = append(parsed, ex)
				}
				expenses = parsed
			}
		}
	} else if hasArg(args, "expense") {
		if exp, ok := asObject(args, "expense"); ok {
			parsed, err := parseEventExpense(ctx, st, exp, participantIDs, next.EventDate, next.Title)
			if err != nil {
				return nil, err
			}
			if len(existingExpenses) == 1 {
				parsed.ID = existingExpenses[0].ID
			}
			expenses = []*store.EventExpense{parsed}
		} else {
			expenses = nil
		}
	}

	beforeGift := giftView{cur.GiftAmountFen, cur.GiftDirection, cur.GiftPersonID}
	if hasArg(args, "gift") {
		if gift, ok := asObject(args, "gift"); ok {
			amount := asInt(gift, "amount_fen", 0)
			if err := positiveFen("gift.amount_fen", amount); err != nil {
				return nil, badInput("%s", err)
			}
			dir := asString(gift, "direction")
			if dir == "" {
				dir = "out"
			}
			if err := oneOf("gift.direction", dir, "in", "out"); err != nil {
				return nil, badInput("%s", err)
			}
			pid := asString(gift, "person_id")
			if pid == "" && len(participantIDs) > 0 {
				pid = participantIDs[0]
			}
			if pid == "" {
				return nil, badInput("记录礼金需要至少一位参与人（或指定 gift.person_id）")
			}
			if err := ensurePerson(ctx, st, pid); err != nil {
				return nil, err
			}
			next.GiftAmountFen = amount
			next.GiftDirection = dir
			next.GiftPersonID = pid
			next.HasGift = true
		} else {
			next.GiftAmountFen = 0
			next.GiftDirection = ""
			next.GiftPersonID = ""
			next.HasGift = false
		}
	}

	changes := map[string]any{}
	diffSet(changes, "title", cur.Title, next.Title)
	diffSet(changes, "event_date", cur.EventDate, next.EventDate)
	diffSet(changes, "type_id", typeIDOf(cur.TypeID), typeIDOf(next.TypeID))
	diffStrings(changes, "locations", cur.Locations, next.Locations)
	diffSet(changes, "summary", cur.Summary, next.Summary)
	diffStrings(changes, "participant_ids", participantIDsOf(cur.Participants), participantIDs)
	diffSet(changes, "expenses", existingExpenses, expenses)
	diffSet(changes, "gift", beforeGift, giftView{next.GiftAmountFen, next.GiftDirection, next.GiftPersonID})

	if len(changes) == 0 {
		return noChanges("update_event", args), nil
	}
	if dryRun(args) {
		return preview("update_event", "qiansi_update_event",
			map[string]any{"id": cur.ID, "title": cur.Title, "event_date": cur.EventDate}, changes), nil
	}

	if err := st.EventUpdate(ctx, &next, participantIDs, expenses); err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"dry_run": false, "action": "update_event", "event": next, "changes": changes}, nil
}

func toolUpdateTransaction(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "transaction_id")
	if id == "" {
		return nil, badInput("transaction_id 必填")
	}
	cur, err := st.TransactionGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("transaction_id 对应的账目不存在")
		}
		return nil, storeErr(err)
	}

	before := *cur
	t := *cur
	if hasArg(args, "person_id") {
		pid := asString(args, "person_id")
		if err := ensurePerson(ctx, st, pid); err != nil {
			return nil, err
		}
		t.PersonID = pid
	}
	if hasArg(args, "kind") {
		k := asString(args, "kind")
		if err := oneOf("kind", k, "gift", "loan", "expense", "other"); err != nil {
			return nil, badInput("%s", err)
		}
		t.Kind = k
	}
	if hasArg(args, "direction") {
		d := asString(args, "direction")
		if err := oneOf("direction", d, "in", "out"); err != nil {
			return nil, badInput("%s", err)
		}
		t.Direction = d
	}
	if hasArg(args, "amount_fen") {
		n := asInt(args, "amount_fen", 0)
		if err := positiveFen("amount_fen", n); err != nil {
			return nil, badInput("%s", err)
		}
		t.AmountFen = n
	}
	if hasArg(args, "title") {
		t.Title = asString(args, "title")
	}
	if hasArg(args, "occurred_at") {
		d, err := normDate("occurred_at", asString(args, "occurred_at"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		t.OccurredAt = d
	}
	if hasArg(args, "due_date") {
		d, err := normDate("due_date", asString(args, "due_date"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		t.DueDate = d
	}
	if hasArg(args, "settled") {
		t.Settled = asBool(args, "settled")
	}
	if hasArg(args, "event_id") {
		eid := asString(args, "event_id")
		if eid != "" {
			if _, err := st.EventGet(ctx, eid); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, badInput("event_id 对应的往来不存在")
				}
				return nil, storeErr(err)
			}
		}
		t.EventID = eid
	}
	if t.PersonID == "" {
		return nil, badInput("person_id 不能为空")
	}
	if t.Kind == "" {
		t.Kind = "other"
	}
	if t.Direction == "" {
		return nil, badInput("direction 不能为空")
	}
	if t.AmountFen <= 0 {
		return nil, badInput("amount_fen 必须大于 0")
	}
	if t.OccurredAt == "" {
		return nil, badInput("occurred_at 不能为空")
	}
	// 与网页端 normalizeTx 同口径：只有借还保留未结清语义。
	if t.Kind != "loan" {
		t.Settled = true
	}
	if t.Settled && t.SettledAt == "" {
		t.SettledAt = t.OccurredAt
	}
	if !t.Settled {
		t.SettledAt = ""
	}

	changes := map[string]any{}
	diffSet(changes, "person_id", before.PersonID, t.PersonID)
	diffSet(changes, "kind", before.Kind, t.Kind)
	diffSet(changes, "direction", before.Direction, t.Direction)
	diffSet(changes, "amount_fen", before.AmountFen, t.AmountFen)
	diffSet(changes, "title", before.Title, t.Title)
	diffSet(changes, "occurred_at", before.OccurredAt, t.OccurredAt)
	diffSet(changes, "due_date", before.DueDate, t.DueDate)
	diffSet(changes, "settled", before.Settled, t.Settled)
	diffSet(changes, "event_id", before.EventID, t.EventID)

	if len(changes) == 0 {
		return noChanges("update_transaction", args), nil
	}
	if dryRun(args) {
		return preview("update_transaction", "qiansi_update_transaction",
			map[string]any{"id": cur.ID, "person_id": cur.PersonID, "amount_fen": cur.AmountFen}, changes), nil
	}

	if err := st.TransactionUpdate(ctx, &t); err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"dry_run": false, "action": "update_transaction", "transaction": t, "changes": changes}, nil
}

func toolUpdateMemo(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "memo_id")
	if id == "" {
		return nil, badInput("memo_id 必填")
	}
	cur, err := st.MemoGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("memo_id 对应的对话不存在")
		}
		return nil, storeErr(err)
	}

	before := *cur
	m := *cur
	if hasArg(args, "content") {
		m.Content = asString(args, "content")
	}
	if hasArg(args, "person_id") {
		pid := asString(args, "person_id")
		if pid != "" {
			if err := ensurePerson(ctx, st, pid); err != nil {
				return nil, err
			}
		}
		m.PersonID = pid
	}
	if hasArg(args, "speaker") {
		s := asString(args, "speaker")
		if err := oneOf("speaker", s, "me", "other"); err != nil {
			return nil, badInput("%s", err)
		}
		m.Speaker = s
	}
	if hasArg(args, "said_at") {
		s, err := normStamp("said_at", asString(args, "said_at"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		m.SaidAt = s
	}
	if hasArg(args, "is_promise") {
		m.IsPromise = asBool(args, "is_promise")
	}
	if hasArg(args, "due_date") {
		d, err := normDate("due_date", asString(args, "due_date"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		m.DueDate = d
	}
	if hasArg(args, "status") {
		s := asString(args, "status")
		if err := oneOf("status", s, "open", "fulfilled", "broken"); err != nil {
			return nil, badInput("%s", err)
		}
		m.Status = s
	}
	if strings.TrimSpace(m.Content) == "" {
		return nil, badInput("content 不能为空")
	}
	if m.SaidAt == "" {
		return nil, badInput("said_at 不能为空")
	}

	changes := map[string]any{}
	diffSet(changes, "content", before.Content, m.Content)
	diffSet(changes, "person_id", before.PersonID, m.PersonID)
	diffSet(changes, "speaker", before.Speaker, m.Speaker)
	diffSet(changes, "said_at", before.SaidAt, m.SaidAt)
	diffSet(changes, "is_promise", before.IsPromise, m.IsPromise)
	diffSet(changes, "due_date", before.DueDate, m.DueDate)
	diffSet(changes, "status", before.Status, m.Status)

	if len(changes) == 0 {
		return noChanges("update_memo", args), nil
	}
	if dryRun(args) {
		return preview("update_memo", "qiansi_update_memo",
			map[string]any{"id": cur.ID, "content": cur.Content}, changes), nil
	}

	if err := st.MemoUpdate(ctx, &m); err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"dry_run": false, "action": "update_memo", "memo": m, "changes": changes}, nil
}

func toolUpdateReminder(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "reminder_id")
	if id == "" {
		return nil, badInput("reminder_id 必填")
	}
	cur, err := st.ReminderGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("reminder_id 对应的提醒不存在")
		}
		return nil, storeErr(err)
	}

	before := *cur
	r := *cur
	if hasArg(args, "title") {
		r.Title = asString(args, "title")
	}
	if hasArg(args, "due_at") {
		d, err := normStamp("due_at", asString(args, "due_at"))
		if err != nil {
			return nil, badInput("%s", err)
		}
		r.DueAt = d
	}
	if hasArg(args, "person_id") {
		pid := asString(args, "person_id")
		if pid != "" {
			if err := ensurePerson(ctx, st, pid); err != nil {
				return nil, err
			}
		}
		r.PersonID = pid
	}
	if hasArg(args, "ref_type") {
		r.RefType = asString(args, "ref_type")
	}
	if hasArg(args, "status") {
		s := asString(args, "status")
		if err := oneOf("status", s, "pending", "done"); err != nil {
			return nil, badInput("%s", err)
		}
		r.Status = s
	}
	if strings.TrimSpace(r.Title) == "" {
		return nil, badInput("title 不能为空")
	}
	if r.DueAt == "" {
		return nil, badInput("due_at 不能为空")
	}

	changes := map[string]any{}
	diffSet(changes, "title", before.Title, r.Title)
	diffSet(changes, "due_at", before.DueAt, r.DueAt)
	diffSet(changes, "person_id", before.PersonID, r.PersonID)
	diffSet(changes, "ref_type", before.RefType, r.RefType)
	diffSet(changes, "status", before.Status, r.Status)

	if len(changes) == 0 {
		return noChanges("update_reminder", args), nil
	}
	if dryRun(args) {
		return preview("update_reminder", "qiansi_update_reminder",
			map[string]any{"id": cur.ID, "title": cur.Title}, changes), nil
	}

	if err := st.ReminderUpdate(ctx, &r); err != nil {
		return nil, storeErr(err)
	}
	// ReminderUpdate 不写 completed_at；标记完成时补一次 ReminderDone。
	if r.Status == "done" {
		if err := st.ReminderDone(ctx, r.ID); err != nil {
			return nil, storeErr(err)
		}
	}
	return map[string]any{"dry_run": false, "action": "update_reminder", "reminder": r, "changes": changes}, nil
}

// ===== 删除实现 =====

func toolDeletePerson(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "person_id")
	if id == "" {
		return nil, badInput("person_id 必填")
	}
	cur, err := st.PersonGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("person_id 对应的联系人不存在")
		}
		return nil, storeErr(err)
	}
	if dryRun(args) {
		return previewDelete("delete_person", "qiansi_delete_person",
			map[string]any{"id": cur.ID, "name": cur.Name},
			"移入回收站，可在网页端恢复；其往来与账目不会被一并删除"), nil
	}
	if err := st.PersonDelete(ctx, id); err != nil {
		return nil, storeErr(err)
	}
	return deleted("delete_person", map[string]any{"id": cur.ID, "name": cur.Name}), nil
}

func toolDeleteEvent(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "event_id")
	if id == "" {
		return nil, badInput("event_id 必填")
	}
	cur, err := st.EventGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("event_id 对应的往来不存在")
		}
		return nil, storeErr(err)
	}
	if dryRun(args) {
		return previewDelete("delete_event", "qiansi_delete_event",
			map[string]any{"id": cur.ID, "title": cur.Title, "event_date": cur.EventDate},
			"移入回收站，可在网页端恢复；关联账目不会一起删除"), nil
	}
	if err := st.EventDelete(ctx, id); err != nil {
		return nil, storeErr(err)
	}
	return deleted("delete_event", map[string]any{"id": cur.ID, "title": cur.Title}), nil
}

func toolDeleteTransaction(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "transaction_id")
	if id == "" {
		return nil, badInput("transaction_id 必填")
	}
	cur, err := st.TransactionGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("transaction_id 对应的账目不存在")
		}
		return nil, storeErr(err)
	}
	if dryRun(args) {
		return previewDelete("delete_transaction", "qiansi_delete_transaction",
			map[string]any{"id": cur.ID, "amount_fen": cur.AmountFen, "title": cur.Title},
			"移入回收站，可在网页端恢复"), nil
	}
	if err := st.TransactionDelete(ctx, id); err != nil {
		return nil, storeErr(err)
	}
	return deleted("delete_transaction", map[string]any{"id": cur.ID, "amount_fen": cur.AmountFen}), nil
}

func toolDeleteMemo(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "memo_id")
	if id == "" {
		return nil, badInput("memo_id 必填")
	}
	cur, err := st.MemoGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("memo_id 对应的对话不存在")
		}
		return nil, storeErr(err)
	}
	if dryRun(args) {
		return previewDelete("delete_memo", "qiansi_delete_memo",
			map[string]any{"id": cur.ID, "content": cur.Content},
			"移入回收站，可在网页端恢复"), nil
	}
	if err := st.MemoDelete(ctx, id); err != nil {
		return nil, storeErr(err)
	}
	return deleted("delete_memo", map[string]any{"id": cur.ID}), nil
}

func toolDeleteReminder(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "reminder_id")
	if id == "" {
		return nil, badInput("reminder_id 必填")
	}
	cur, err := st.ReminderGet(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, badInput("reminder_id 对应的提醒不存在")
		}
		return nil, storeErr(err)
	}
	if dryRun(args) {
		return previewDelete("delete_reminder", "qiansi_delete_reminder",
			map[string]any{"id": cur.ID, "title": cur.Title, "due_at": cur.DueAt},
			"移入回收站，可在网页端恢复"), nil
	}
	if err := st.ReminderDelete(ctx, id); err != nil {
		return nil, storeErr(err)
	}
	return deleted("delete_reminder", map[string]any{"id": cur.ID}), nil
}

// ===== dry-run 辅助 =====

// dryRun 默认 true：只有显式传 dry_run=false 才真正落库。
// 客户端漏传、传错类型都按「只预览」处理，宁可多确认一次也不误改数据。
func dryRun(args map[string]any) bool {
	v, ok := args["dry_run"]
	if !ok {
		return true
	}
	b, ok := v.(bool)
	return !ok || b
}

func preview(action, tool string, target, changes map[string]any) map[string]any {
	return map[string]any{
		"dry_run": true,
		"action":  action,
		"target":  target,
		"changes": changes,
		"note":    "未写入任何数据。确认预览无误后，以 dry_run=false 再次调用 " + tool + " 执行。",
	}
}

// previewDelete 是删除类工具的预览：没有 before/after 字段差异，重点是说明后果。
func previewDelete(action, tool string, target map[string]any, impact string) map[string]any {
	return map[string]any{
		"dry_run": true,
		"action":  action,
		"target":  target,
		"impact":  impact,
		"note":    "未删除任何数据。确认无误后，以 dry_run=false 再次调用 " + tool + " 执行。",
	}
}

func deleted(action string, target map[string]any) map[string]any {
	return map[string]any{
		"dry_run": false,
		"action":  action,
		"deleted": target,
	}
}

func noChanges(action string, args map[string]any) map[string]any {
	return map[string]any{
		"dry_run": dryRun(args),
		"action":  action,
		"changes": map[string]any{},
		"note":    "没有字段需要修改。",
	}
}

func hasArg(args map[string]any, key string) bool {
	_, ok := args[key]
	return ok
}

func diffSet(changes map[string]any, key string, before, after any) {
	if !reflect.DeepEqual(before, after) {
		changes[key] = map[string]any{"from": before, "to": after}
	}
}

func diffStrings(changes map[string]any, key string, before, after []string) {
	if len(before) == 0 && len(after) == 0 {
		return
	}
	if !reflect.DeepEqual(before, after) {
		changes[key] = map[string]any{"from": before, "to": after}
	}
}

func diffInts(changes map[string]any, key string, before, after []int) {
	if len(before) == 0 && len(after) == 0 {
		return
	}
	if !reflect.DeepEqual(before, after) {
		changes[key] = map[string]any{"from": before, "to": after}
	}
}

func categoryIDsOf(cats []*store.PersonCategory) []int {
	out := make([]int, 0, len(cats))
	for _, c := range cats {
		out = append(out, c.ID)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func participantIDsOf(people []*store.Person) []string {
	out := make([]string, 0, len(people))
	for _, p := range people {
		out = append(out, p.ID)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func typeIDOf(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// eventExpensesOf 取出事件表单认领的开销明细（不是手工挂上来的其它 expense）。
func eventExpensesOf(e *store.Event) []*store.EventExpense {
	if len(e.FormExpenses) > 0 {
		out := make([]*store.EventExpense, len(e.FormExpenses))
		for i, ex := range e.FormExpenses {
			cp := *ex
			out[i] = &cp
		}
		return out
	}
	// 回落：详情未带 form_expenses 时，用 expenses 列表里与指针对上的那条
	if e.ExpenseTransactionID == "" {
		return nil
	}
	for _, t := range e.Expenses {
		if t.ID == e.ExpenseTransactionID {
			return []*store.EventExpense{{
				ID:         t.ID,
				PersonID:   t.PersonID,
				AmountFen:  t.AmountFen,
				Title:      t.Title,
				OccurredAt: t.OccurredAt,
			}}
		}
	}
	return nil
}

// parseEventExpense 把 update_event 的 expense 参数翻成 EventExpense。
func parseEventExpense(ctx context.Context, st *store.Store, exp map[string]any, participantIDs []string, eventDate, eventTitle string) (*store.EventExpense, error) {
	amount := asInt(exp, "amount_fen", 0)
	if err := positiveFen("expense.amount_fen", amount); err != nil {
		return nil, badInput("%s", err)
	}
	pid := asString(exp, "person_id")
	if pid == "" && len(participantIDs) > 0 {
		pid = participantIDs[0]
	}
	if pid == "" {
		return nil, badInput("记录开销需要至少一位参与人（或指定 expense.person_id）")
	}
	if err := ensurePerson(ctx, st, pid); err != nil {
		return nil, err
	}
	occurredAt, err := normDate("expense.occurred_at", defaultString(asString(exp, "occurred_at"), eventDate))
	if err != nil {
		return nil, badInput("%s", err)
	}
	return &store.EventExpense{
		PersonID:   pid,
		AmountFen:  amount,
		Title:      defaultString(asString(exp, "title"), eventTitle),
		OccurredAt: occurredAt,
	}, nil
}

type giftView struct {
	AmountFen int    `json:"amount_fen"`
	Direction string `json:"direction,omitempty"`
	PersonID  string `json:"person_id,omitempty"`
}
