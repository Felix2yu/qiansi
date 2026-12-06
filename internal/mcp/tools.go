package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/qiansi/app/internal/store"
)

// toolError 区分「用户能纠正的参数错误」与「内部故障」：
// 前者把 msg 原样给客户端，后者只回通用文案并记服务端日志，避免泄露 SQLite 细节。
type toolError struct {
	msg   string
	cause error
}

func (e *toolError) Error() string { return e.msg }

func badInput(format string, a ...any) error {
	return &toolError{msg: fmt.Sprintf(format, a...)}
}

func storeErr(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return &toolError{msg: "记录不存在，可能已经被删除"}
	}
	return &toolError{msg: "查询失败，请检查参数或稍后重试", cause: err}
}

type toolFunc func(ctx context.Context, st *store.Store, args map[string]any) (any, error)

type toolDef struct {
	name        string
	description string
	schema      map[string]any
	run         toolFunc
	// write 标记会落库的工具；只读工具零值即可。
	write bool
	// idempotent 仅对写工具有意义（例如同一天重复打卡是幂等的）。
	idempotent bool
	// destructive 标记会删除/覆盖数据的工具，客户端据此加强确认。
	destructive bool
}

func (s *Server) registerTools(allowWrite bool) {
	s.tools = []toolDef{
		{
			name: "qiansi_search",
			description: "跨联系人、往来（事件）、对话、金钱、纪念日做一次全局检索。" +
				"不确定某人或某事在哪里时先用它；拿到 id 后再用对应的详情工具。",
			schema: objectSchema(map[string]any{
				"query":    stringProp("搜索关键词，匹配姓名/昵称/备注/标题/内容等"),
				"per_type": intProp("每类最多返回几条，默认 5，上限 20", 1, 20),
			}, "query"),
			run: toolSearch,
		},
		{
			name: "qiansi_list_people",
			description: "列出联系人，可按关键词、亲密度等级、圈子、标签、性别与归档状态筛选。" +
				"默认不含归档的人。返回每个人附带的往来小结（礼金收支、最近接触、见面次数）。",
			schema: objectSchema(map[string]any{
				"query":            stringProp("按姓名/昵称/备注模糊搜索"),
				"grade":            intProp("亲密度等级 0-5，0 表示不限", 0, 5),
				"category_id":      intProp("圈子 id，可先用 qiansi_taxonomy 查", 0, 0),
				"tag_id":           intProp("标签 id，可先用 qiansi_taxonomy 查", 0, 0),
				"gender":           enumProp("性别筛选", "M", "F", "none"),
				"include_archived": boolProp("是否把已归档的人一起列出，默认 false"),
				"only_archived":    boolProp("只看已归档的人，默认 false"),
				"sort":             enumProp("排序方式：frequent = 按见面次数从多到少；留空按亲密度与更新时间", "frequent"),
				"limit":            intProp("每页条数，默认 50，上限 200", 1, 200),
				"offset":           intProp("偏移量，默认 0", 0, 0),
			}),
			run: toolListPeople,
		},
		{
			name: "qiansi_get_person",
			description: "按 person_id 取一个联系人的完整档案：基本信息、自定义字段、往来小结与关系边。" +
				"需要时间线时再调 qiansi_person_timeline。",
			schema: objectSchema(map[string]any{
				"person_id": stringProp("联系人 id（UUID），可先用 qiansi_search / qiansi_list_people 获取"),
			}, "person_id"),
			run: toolGetPerson,
		},
		{
			name:        "qiansi_person_timeline",
			description: "取某个联系人的时间线：往来、对话、金钱、纪念日等按时间倒序合并。",
			schema: objectSchema(map[string]any{
				"person_id": stringProp("联系人 id"),
				"limit":     intProp("最多返回几条，默认 100，上限 500", 1, 500),
			}, "person_id"),
			run: toolPersonTimeline,
		},
		{
			name: "qiansi_list_events",
			description: "列出一段段往来（事件），可按联系人、关键词、类型与日期区间筛选。" +
				"返回标题、日期、地点、参与人、开销/礼金汇总。",
			schema: objectSchema(map[string]any{
				"person_id": stringProp("只看此人参与的往来"),
				"query":     stringProp("按标题/摘要/地点模糊搜索"),
				"type_id":   intProp("事件类型 id，可先用 qiansi_taxonomy 查", 0, 0),
				"from":      stringProp("起始日期 YYYY-MM-DD，含端点"),
				"to":        stringProp("结束日期 YYYY-MM-DD，含端点"),
				"limit":     intProp("每页条数，默认 50，上限 200", 1, 200),
				"offset":    intProp("偏移量，默认 0", 0, 0),
			}),
			run: toolListEvents,
		},
		{
			name:        "qiansi_get_event",
			description: "按 event_id 取一场往来的完整信息，含参与人、认领的开销、礼金与关联的货殖账单。",
			schema: objectSchema(map[string]any{
				"event_id": stringProp("往来 id（UUID）"),
			}, "event_id"),
			run: toolGetEvent,
		},
		{
			name:        "qiansi_list_transactions",
			description: "列出金钱往来（礼金/借还/开销）。金额单位是「分」。可按联系人、类型、结清状态与日期筛选。",
			schema: objectSchema(map[string]any{
				"person_id": stringProp("只看此人的账目"),
				"kind":      enumProp("账目类型：gift 礼金 / loan 借还 / expense 开销 / other 其它"),
				"settled":   boolProp("true 只看已结清，false 只看未结清；不传则不限"),
				"from":      stringProp("起始日期 YYYY-MM-DD，含端点"),
				"to":        stringProp("结束日期 YYYY-MM-DD，含端点"),
				"limit":     intProp("每页条数，默认 50，上限 200", 1, 200),
				"offset":    intProp("偏移量，默认 0", 0, 0),
			}),
			run: toolListTransactions,
		},
		{
			name:        "qiansi_list_memos",
			description: "列出对话记录与承诺。is_promise=true 的是「答应了别人」的承诺，status=open 表示还没兑现。",
			schema: objectSchema(map[string]any{
				"person_id":     stringProp("只看与此人的对话"),
				"promises_only": boolProp("只看承诺，默认 false"),
				"limit":         intProp("每页条数，默认 50，上限 200", 1, 200),
				"offset":        intProp("偏移量，默认 0", 0, 0),
			}),
			run: toolListMemos,
		},
		{
			name:        "qiansi_list_reminders",
			description: "列出自定义提醒（不含纪念日/承诺的派生待办）。status=pending 只看未完成。",
			schema: objectSchema(map[string]any{
				"status": enumProp("状态：pending 未完成 / done 已完成；不传则不限"),
				"limit":  intProp("每页条数，默认 50，上限 200", 1, 200),
				"offset": intProp("偏移量，默认 0", 0, 0),
			}),
			run: toolListReminders,
		},
		{
			name:        "qiansi_dashboard",
			description: "总览统计：联系人数、往来数、7 天内待办、今日到期、借出/借入未结金额（分）、待兑现承诺数。",
			schema:      objectSchema(map[string]any{}),
			run:         toolDashboard,
		},
		{
			name: "qiansi_drift_list",
			description: "「渐远名单」：按每个人的联系节奏算出谁该联系了，逾期最久的排前面。" +
				"适合回答「我最近该联系谁」。",
			schema: objectSchema(map[string]any{
				"only_overdue": boolProp("只看已逾期的，默认 false"),
				"limit":        intProp("最多返回几条，默认 50，上限 200", 1, 200),
				"offset":       intProp("偏移量，默认 0", 0, 0),
			}),
			run: toolDriftList,
		},
		{
			name:        "qiansi_meetings",
			description: "见面总览：所有见过面的联系人，最久没见的排前面，附见面次数与平均间隔天数。",
			schema:      objectSchema(map[string]any{}),
			run:         toolMeetings,
		},
		{
			name: "qiansi_taxonomy",
			description: "取全部字典与配置：圈子、标签、事件类型、关系类型、联系节奏表。" +
				"在按 category_id / tag_id / type_id 筛选前先调它拿 id。",
			schema: objectSchema(map[string]any{}),
			run:    toolTaxonomy,
		},
		{
			name:        "qiansi_global_timeline",
			description: "全局时间线：所有往来、对话、金钱、纪念日按时间倒序合并，用于了解最近发生了什么。",
			schema: objectSchema(map[string]any{
				"limit": intProp("最多返回几条，默认 50，上限 200", 1, 200),
			}),
			run: toolGlobalTimeline,
		},
	}
	s.byName = make(map[string]toolFunc, len(s.tools))
	for _, t := range s.tools {
		s.byName[t.name] = t.run
	}
	if allowWrite {
		for _, t := range append(writeTools(), mutateTools()...) {
			s.tools = append(s.tools, t)
			s.byName[t.name] = t.run
		}
	}
}

func (s *Server) toolDescriptors() []map[string]any {
	out := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		readOnly := !t.write
		idempotent := t.idempotent
		if readOnly {
			idempotent = true
		}
		out = append(out, map[string]any{
			"name":        t.name,
			"description": t.description,
			"inputSchema": t.schema,
			// 写工具 readOnlyHint=false：客户端会据此在调用前向用户确认；
			// 删除类再标 destructiveHint，提示后果不可逆（牵丝实际是软删除）。
			"annotations": map[string]any{
				"readOnlyHint":    readOnly,
				"destructiveHint": t.destructive,
				"idempotentHint":  idempotent,
				"openWorldHint":   false,
			},
		})
	}
	return out
}

// ===== 工具实现 =====

func toolSearch(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	q := asString(args, "query")
	if q == "" {
		return nil, badInput("query 不能为空")
	}
	res, err := st.Search(ctx, q, limitArg(args, "per_type", 5, 20))
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"query": q, "results": res}, nil
}

func toolListPeople(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	f := store.PeopleFilter{
		Q:          asString(args, "query"),
		CategoryID: asInt(args, "category_id", 0),
		Grade:      asInt(args, "grade", 0),
		TagID:      asInt(args, "tag_id", 0),
		Gender:     asString(args, "gender"),
		Sort:       asString(args, "sort"),
	}
	limit := limitArg(args, "limit", 50, 200)
	offset := offsetArg(args)
	list, err := st.PersonListBy(ctx, f, asBool(args, "include_archived"), asBool(args, "only_archived"), limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"people": list, "count": len(list), "limit": limit, "offset": offset}, nil
}

func toolGetPerson(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "person_id")
	if id == "" {
		return nil, badInput("person_id 不能为空")
	}
	p, fields, err := st.PersonDetail(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	if p == nil {
		return nil, badInput("person_id 对应的联系人不存在")
	}
	rels, err := st.RelationshipsOf(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"person": p, "fields": fields, "relationships": rels}, nil
}

func toolPersonTimeline(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "person_id")
	if id == "" {
		return nil, badInput("person_id 不能为空")
	}
	limit := limitArg(args, "limit", 100, 500)
	items, err := st.PersonTimeline(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	total := len(items)
	truncated := false
	if total > limit {
		items = items[:limit]
		truncated = true
	}
	return map[string]any{"person_id": id, "items": items, "total": total, "truncated": truncated}, nil
}

func toolListEvents(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	limit := limitArg(args, "limit", 50, 200)
	offset := offsetArg(args)
	f := store.EventFilter{
		PersonID: asString(args, "person_id"),
		Q:        asString(args, "query"),
		TypeID:   asInt(args, "type_id", 0),
		From:     asString(args, "from"),
		To:       asString(args, "to"),
		Limit:    limit,
		Offset:   offset,
	}
	list, err := st.EventList(ctx, f)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"events": list, "count": len(list), "limit": limit, "offset": offset}, nil
}

func toolGetEvent(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "event_id")
	if id == "" {
		return nil, badInput("event_id 不能为空")
	}
	e, err := st.EventGet(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	if e == nil {
		return nil, badInput("event_id 对应的往来不存在")
	}
	return e, nil
}

func toolListTransactions(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	limit := limitArg(args, "limit", 50, 200)
	offset := offsetArg(args)
	f := store.TxFilter{
		PersonID: asString(args, "person_id"),
		Kind:     asString(args, "kind"),
		Settled:  optBool(args, "settled"),
		From:     asString(args, "from"),
		To:       asString(args, "to"),
		Limit:    limit,
		Offset:   offset,
	}
	list, err := st.TransactionList(ctx, f)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"transactions": list, "count": len(list), "limit": limit, "offset": offset}, nil
}

func toolListMemos(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	limit := limitArg(args, "limit", 50, 200)
	offset := offsetArg(args)
	list, err := st.MemoList(ctx, asString(args, "person_id"), asBool(args, "promises_only"), limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"memos": list, "count": len(list), "limit": limit, "offset": offset}, nil
}

func toolListReminders(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	limit := limitArg(args, "limit", 50, 200)
	offset := offsetArg(args)
	list, err := st.ReminderList(ctx, asString(args, "status"), limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"reminders": list, "count": len(list), "limit": limit, "offset": offset}, nil
}

func toolDashboard(ctx context.Context, st *store.Store, _ map[string]any) (any, error) {
	stats, err := st.DashboardStats(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	return stats, nil
}

func toolDriftList(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	limit := limitArg(args, "limit", 50, 200)
	offset := offsetArg(args)
	list, err := st.DriftList(ctx, store.DriftFilter{
		OnlyOverdue: asBool(args, "only_overdue"),
		Limit:       limit,
		Offset:      offset,
	})
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"people": list, "count": len(list), "limit": limit, "offset": offset}, nil
}

func toolMeetings(ctx context.Context, st *store.Store, _ map[string]any) (any, error) {
	list, err := st.MeetingOverview(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"people": list, "count": len(list)}, nil
}

func toolTaxonomy(ctx context.Context, st *store.Store, _ map[string]any) (any, error) {
	categories, err := st.CategoryList(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	tags, err := st.TagList(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	eventTypes, err := st.EventTypeList(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	relTypes, err := st.RelationshipTypes(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	rhythm, err := st.ContactRhythm(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{
		"categories":         categories,
		"tags":               tags,
		"event_types":        eventTypes,
		"relationship_types": relTypes,
		"contact_rhythm":     rhythm,
	}, nil
}

func toolGlobalTimeline(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	limit := limitArg(args, "limit", 50, 200)
	items, err := st.GlobalTimeline(ctx, limit)
	if err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}

// ===== 写工具 =====
//
// 只做「新增」与幂等打卡，不提供修改/删除：AI 客户端最容易把「帮我记一下」
// 变成脏数据，而纠正一笔错账比补一条记录成本高得多。需要改删请回网页端。

func writeTools() []toolDef {
	return []toolDef{
		{
			name: "qiansi_add_memo",
			description: "记录一条对话或承诺。会写入数据：新增一条备忘，不修改已有记录。" +
				"is_promise=true 表示答应了对方的事，可配 due_date；调用前请向用户确认内容。",
			schema: objectSchema(map[string]any{
				"content":    stringProp("对话内容或承诺原文，必填"),
				"person_id":  stringProp("与谁说的；可先用 qiansi_search / qiansi_list_people 获取"),
				"speaker":    enumProp("谁说的：me 我 / other 对方，默认 other", "me", "other"),
				"said_at":    stringProp("发生时间，YYYY-MM-DD 或带 T 的时间；默认今天"),
				"is_promise": boolProp("是否是一条承诺，默认 false"),
				"due_date":   stringProp("承诺的截止日期 YYYY-MM-DD，可选"),
			}, "content"),
			write: true,
			run:   toolAddMemo,
		},
		{
			name: "qiansi_checkin_contact",
			description: "记一次「已联系过」，把该联系人的联系节奏往后推。同一天重复调用是幂等的。" +
				"不会新增往来或账目；需要记录具体聊了什么请用 qiansi_add_memo。",
			schema: objectSchema(map[string]any{
				"person_id": stringProp("联系人 id"),
			}, "person_id"),
			write:      true,
			idempotent: true,
			run:        toolCheckinContact,
		},
		{
			name: "qiansi_create_reminder",
			description: "新增一条自定义提醒（写入数据）。due_at 为触发日期/时间；" +
				"与某人相关的提醒可带 person_id。",
			schema: objectSchema(map[string]any{
				"title":     stringProp("提醒标题，必填"),
				"due_at":    stringProp("到期时间，YYYY-MM-DD 或 YYYY-MM-DDTHH:MM:SS，必填"),
				"person_id": stringProp("关联联系人 id，可选"),
				"ref_type":  stringProp("来源类型，默认 custom；一般不用填"),
			}, "title", "due_at"),
			write: true,
			run:   toolCreateReminder,
		},
		{
			name: "qiansi_create_person",
			description: "新增一位联系人（写入数据）。默认会按姓名/电话/微信查重，" +
				"发现疑似重复时拒绝创建；确认不是同一人再传 allow_duplicate=true。",
			schema: objectSchema(map[string]any{
				"name":              stringProp("姓名，必填"),
				"nickname":          stringProp("昵称"),
				"gender":            enumProp("性别：M 男 / F 女"),
				"phone":             stringProp("电话"),
				"wechat":            stringProp("微信号"),
				"birthday":          stringProp("生日 YYYY-MM-DD"),
				"birthday_is_lunar": boolProp("生日是否农历，默认 false"),
				"location":          stringProp("所在地"),
				"notes":             stringProp("备注"),
				"grade":             intProp("亲密度 0-5，默认 0", 0, 5),
				"category_ids":      intArrayProp("圈子 id 列表，可先用 qiansi_taxonomy 查"),
				"allow_duplicate":   boolProp("已确认不是重复联系人时传 true"),
			}, "name"),
			write: true,
			run:   toolCreatePerson,
		},
		{
			name: "qiansi_create_transaction",
			description: "新增一笔金钱往来（写入数据）。金额单位是「分」。" +
				"gift 礼金 / loan 借还 / expense 开销 / other 其它；" +
				"只有 loan 才有未结清语义，其它类型会自动置为已结清。",
			schema: objectSchema(map[string]any{
				"person_id":   stringProp("账目归属的联系人 id，必填"),
				"kind":        enumProp("类型：gift 礼金 / loan 借还 / expense 开销 / other 其它，默认 other"),
				"direction":   enumProp("方向：in 我收到 / out 我支出，必填"),
				"amount_fen":  intProp("金额（分），必须大于 0", 1, 0),
				"title":       stringProp("摘要，如「婚礼礼金」"),
				"occurred_at": stringProp("发生日期 YYYY-MM-DD，默认今天"),
				"due_date":    stringProp("借还的约定归还日期 YYYY-MM-DD，可选"),
				"settled":     boolProp("借还是否已结清，默认 false"),
				"event_id":    stringProp("关联的往来 id，可选"),
			}, "person_id", "direction", "amount_fen"),
			write: true,
			run:   toolCreateTransaction,
		},
		{
			name: "qiansi_create_event",
			description: "新增一场往来（写入数据），可同时带上这场往来的开销明细与礼金。" +
				"participant_ids 是参与人；开销/礼金里的归属人缺省取首位参与人。" +
				"开销可用 expenses 数组分笔记录（晚饭、门票等），也可用单笔 expense。",
			schema: objectSchema(map[string]any{
				"title":           stringProp("往来标题，如「张三婚礼」，必填"),
				"event_date":      stringProp("发生日期 YYYY-MM-DD，必填"),
				"participant_ids": stringArrayProp("参与人 id 列表"),
				"type_id":         intProp("事件类型 id，可先用 qiansi_taxonomy 查", 0, 0),
				"locations":       stringArrayProp("地点列表"),
				"summary":         stringProp("摘要"),
				"expenses": arrayProp("开销明细列表（与 expense 二选一，优先）；每笔一条 expense 账", map[string]any{
					"person_id":   stringProp("开销归属人，默认首位参与人"),
					"amount_fen":  intProp("金额（分），必须大于 0", 1, 0),
					"title":       stringProp("摘要，如「晚饭」「门票」"),
					"occurred_at": stringProp("发生日期，默认沿用 event_date"),
				}),
				"expense": objectProp("单笔开销（兼容旧参数；有 expenses 时忽略）", map[string]any{
					"person_id":   stringProp("开销归属人，默认首位参与人"),
					"amount_fen":  intProp("金额（分），必须大于 0", 1, 0),
					"title":       stringProp("摘要，默认沿用往来标题"),
					"occurred_at": stringProp("发生日期，默认沿用 event_date"),
				}),
				"gift": objectProp("这场往来的礼金", map[string]any{
					"person_id":  stringProp("礼金归属人，默认首位参与人"),
					"amount_fen": intProp("金额（分），必须大于 0", 1, 0),
					"direction":  enumProp("方向：in 我收到 / out 我支出，默认 out", "in", "out"),
				}),
			}, "title", "event_date"),
			write: true,
			run:   toolCreateEvent,
		},
	}
}

func toolAddMemo(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	content := asString(args, "content")
	if content == "" {
		return nil, badInput("content 必填：对话内容不能为空")
	}
	personID := asString(args, "person_id")
	if personID != "" {
		if err := ensurePerson(ctx, st, personID); err != nil {
			return nil, err
		}
	}
	speaker := asString(args, "speaker")
	if speaker == "" {
		speaker = "other"
	}
	if err := oneOf("speaker", speaker, "me", "other"); err != nil {
		return nil, badInput("%s", err)
	}
	saidAt := asString(args, "said_at")
	if saidAt == "" {
		saidAt = nowDay()
	}
	saidAt, err := normStamp("said_at", saidAt)
	if err != nil {
		return nil, badInput("%s", err)
	}
	dueDate := asString(args, "due_date")
	if dueDate, err = normDate("due_date", dueDate); err != nil {
		return nil, badInput("%s", err)
	}
	m := &store.Memo{
		PersonID:  personID,
		Speaker:   speaker,
		Content:   content,
		SaidAt:    saidAt,
		IsPromise: asBool(args, "is_promise"),
		DueDate:   dueDate,
		Status:    "open",
	}
	if err := st.MemoCreate(ctx, m); err != nil {
		return nil, storeErr(err)
	}
	return m, nil
}

func toolCheckinContact(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	id := asString(args, "person_id")
	if err := ensurePerson(ctx, st, id); err != nil {
		return nil, err
	}
	if err := st.ContactCheckin(ctx, id); err != nil {
		return nil, storeErr(err)
	}
	return map[string]any{"ok": true, "person_id": id, "day": nowDay()}, nil
}

func toolCreateReminder(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	title := asString(args, "title")
	if title == "" {
		return nil, badInput("title 必填")
	}
	dueAt, err := normStamp("due_at", asString(args, "due_at"))
	if err != nil {
		return nil, badInput("%s", err)
	}
	if dueAt == "" {
		return nil, badInput("due_at 必填，且需为 YYYY-MM-DD 或 YYYY-MM-DDTHH:MM:SS")
	}
	personID := asString(args, "person_id")
	if personID != "" {
		if err := ensurePerson(ctx, st, personID); err != nil {
			return nil, err
		}
	}
	refType := asString(args, "ref_type")
	if refType == "" {
		refType = "custom"
	}
	r := &store.Reminder{
		PersonID: personID,
		RefType:  refType,
		Title:    title,
		DueAt:    dueAt,
		Status:   "pending",
	}
	if err := st.ReminderCreate(ctx, r); err != nil {
		return nil, storeErr(err)
	}
	return r, nil
}

func toolCreatePerson(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	name := asString(args, "name")
	if name == "" {
		return nil, badInput("name 必填")
	}
	gender, err := normGender(asString(args, "gender"))
	if err != nil {
		return nil, badInput("%s", err)
	}
	birthday, err := normDate("birthday", asString(args, "birthday"))
	if err != nil {
		return nil, badInput("%s", err)
	}
	grade := asInt(args, "grade", 0)
	if grade < 0 || grade > 5 {
		return nil, badInput("grade 只能是 0-5")
	}
	phone := asString(args, "phone")
	wechat := asString(args, "wechat")
	dups, err := st.PersonDuplicates(ctx, name, phone, wechat, "")
	if err != nil {
		return nil, storeErr(err)
	}
	if len(dups) > 0 && !asBool(args, "allow_duplicate") {
		return nil, badInput("疑似重复联系人：%s。确认不是同一人请传 allow_duplicate=true",
			formatDuplicates(dups))
	}
	p := &store.Person{
		Name:            name,
		Nickname:        asString(args, "nickname"),
		Gender:          gender,
		Phone:           phone,
		Wechat:          wechat,
		Birthday:        birthday,
		BirthdayIsLunar: asBool(args, "birthday_is_lunar"),
		Location:        asString(args, "location"),
		Notes:           asString(args, "notes"),
		Grade:           grade,
		CategoryIDs:     asIntSlice(args, "category_ids"),
	}
	if err := st.PersonCreate(ctx, p); err != nil {
		return nil, storeErr(err)
	}
	res := map[string]any{"person": p}
	if err := st.SyncBirthdayAnniversary(ctx, p); err != nil {
		log.Printf("[mcp] sync birthday anniversary for %s: %v", p.ID, err)
		res["warning"] = "联系人已创建，但生日纪念日生成失败，请在网页端检查生日设置"
	}
	return res, nil
}

func toolCreateTransaction(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	personID := asString(args, "person_id")
	if err := ensurePerson(ctx, st, personID); err != nil {
		return nil, err
	}
	kind := asString(args, "kind")
	if kind == "" {
		kind = "other"
	}
	if err := oneOf("kind", kind, "gift", "loan", "expense", "other"); err != nil {
		return nil, badInput("%s", err)
	}
	direction := asString(args, "direction")
	if direction == "" {
		return nil, badInput("direction 必填：in（我收到）/ out（我支出）")
	}
	if err := oneOf("direction", direction, "in", "out"); err != nil {
		return nil, badInput("%s", err)
	}
	amount := asInt(args, "amount_fen", 0)
	if err := positiveFen("amount_fen", amount); err != nil {
		return nil, badInput("%s", err)
	}
	occurredAt := asString(args, "occurred_at")
	if occurredAt == "" {
		occurredAt = nowDay()
	}
	occurredAt, err := normDate("occurred_at", occurredAt)
	if err != nil {
		return nil, badInput("%s", err)
	}
	dueDate, err := normDate("due_date", asString(args, "due_date"))
	if err != nil {
		return nil, badInput("%s", err)
	}
	eventID := asString(args, "event_id")
	if eventID != "" {
		if _, err := st.EventGet(ctx, eventID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, badInput("event_id 对应的往来不存在")
			}
			return nil, storeErr(err)
		}
	}
	t := &store.Transaction{
		PersonID:   personID,
		Kind:       kind,
		Direction:  direction,
		AmountFen:  amount,
		Title:      asString(args, "title"),
		OccurredAt: occurredAt,
		DueDate:    dueDate,
		EventID:    eventID,
	}
	// 与网页端 normalizeTx 同口径：只有借还才有未结清语义。
	t.Settled = kind != "loan" || asBool(args, "settled")
	if err := st.TransactionCreate(ctx, t); err != nil {
		return nil, storeErr(err)
	}
	return t, nil
}

func toolCreateEvent(ctx context.Context, st *store.Store, args map[string]any) (any, error) {
	title := asString(args, "title")
	if title == "" {
		return nil, badInput("title 必填")
	}
	eventDate, err := normDate("event_date", asString(args, "event_date"))
	if err != nil {
		return nil, badInput("%s", err)
	}
	if eventDate == "" {
		return nil, badInput("event_date 必填，且需为 YYYY-MM-DD")
	}
	participants := cleanStrings(asStringSlice(args, "participant_ids"))
	locations := cleanStrings(asStringSlice(args, "locations"))
	e := &store.Event{
		Title:     title,
		EventDate: eventDate,
		Locations: locations,
		Summary:   asString(args, "summary"),
	}
	if len(locations) > 0 {
		e.Location = strings.Join(locations, " · ")
	}
	if typeID := asInt(args, "type_id", 0); typeID > 0 {
		e.TypeID = &typeID
	}

	var expenses []*store.EventExpense
	if exp, ok := asObject(args, "expense"); ok {
		amount := asInt(exp, "amount_fen", 0)
		if err := positiveFen("expense.amount_fen", amount); err != nil {
			return nil, badInput("%s", err)
		}
		pid := asString(exp, "person_id")
		if pid == "" && len(participants) > 0 {
			pid = participants[0]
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
		expenses = append(expenses, &store.EventExpense{
			PersonID:   pid,
			AmountFen:  amount,
			Title:      defaultString(asString(exp, "title"), title),
			OccurredAt: occurredAt,
		})
	}
	// expenses 数组优先于单笔 expense：晚饭/门票等多行明细
	if list, ok := args["expenses"]; ok && list != nil {
		arr, ok := list.([]any)
		if !ok {
			return nil, badInput("expenses 必须是数组")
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
				amount := asInt(m, "amount_fen", 0)
				if err := positiveFen(fmt.Sprintf("expenses[%d].amount_fen", i), amount); err != nil {
					return nil, badInput("%s", err)
				}
				pid := asString(m, "person_id")
				if pid == "" && len(participants) > 0 {
					pid = participants[0]
				}
				if pid == "" {
					return nil, badInput("记录开销需要至少一位参与人（或指定 person_id）")
				}
				if err := ensurePerson(ctx, st, pid); err != nil {
					return nil, err
				}
				occurredAt, err := normDate("occurred_at", defaultString(asString(m, "occurred_at"), eventDate))
				if err != nil {
					return nil, badInput("%s", err)
				}
				parsed = append(parsed, &store.EventExpense{
					PersonID:   pid,
					AmountFen:  amount,
					Title:      defaultString(asString(m, "title"), title),
					OccurredAt: occurredAt,
				})
			}
			expenses = parsed
		}
	}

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
		if pid == "" && len(participants) > 0 {
			pid = participants[0]
		}
		if pid == "" {
			return nil, badInput("记录礼金需要至少一位参与人（或指定 gift.person_id）")
		}
		if err := ensurePerson(ctx, st, pid); err != nil {
			return nil, err
		}
		e.HasGift = true
		e.GiftAmountFen = amount
		e.GiftDirection = dir
		e.GiftPersonID = pid
	}

	if err := st.EventCreate(ctx, e, participants, expenses); err != nil {
		return nil, storeErr(err)
	}
	return e, nil
}

// ===== 参数与 schema 辅助 =====

func objectSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func intProp(desc string, min, max int) map[string]any {
	p := map[string]any{"type": "integer", "description": desc, "minimum": min}
	if max > 0 {
		p["maximum"] = max
	}
	return p
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

func asString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	}
	return ""
}

func asInt(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n)
		}
	case float64:
		return int(t)
	case int:
		return t
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return def
}

func asBool(args map[string]any, key string) bool {
	v, ok := args[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

func optBool(args map[string]any, key string) *bool {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return &b
}

// limitArg 夹取分页大小：<=0 用默认值，超过上限按上限算，防止一次拉爆整库。
func limitArg(args map[string]any, key string, def, max int) int {
	v := asInt(args, key, def)
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

func offsetArg(args map[string]any) int {
	if v := asInt(args, "offset", 0); v > 0 {
		return v
	}
	return 0
}

func stringArrayProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "string"},
	}
}

// arrayProp 对象数组属性（如开销明细 expenses）。
func arrayProp(desc string, itemProps map[string]any) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items": map[string]any{
			"type":                 "object",
			"properties":           itemProps,
			"additionalProperties": false,
		},
	}
}

func intArrayProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "integer"},
	}
}

func objectProp(desc string, props map[string]any) map[string]any {
	return map[string]any{
		"type":                 "object",
		"description":          desc,
		"properties":           props,
		"additionalProperties": false,
	}
}

func asObject(args map[string]any, key string) (map[string]any, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

func asStringSlice(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	}
	return nil
}

func asIntSlice(args map[string]any, key string) []int {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(arr))
	for _, item := range arr {
		if n, ok := toInt(item); ok {
			out = append(out, n)
		}
	}
	return out
}

func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n), true
		}
	case float64:
		return int(t), true
	case int:
		return t, true
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n, true
		}
	}
	return 0, false
}

// ensurePerson 在写库前确认联系人存在（且不在回收站），给出可读的提示。
func ensurePerson(ctx context.Context, st *store.Store, id string) error {
	if id == "" {
		return badInput("person_id 不能为空")
	}
	if _, err := st.PersonGet(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return badInput("person_id 对应的联系人不存在")
		}
		return storeErr(err)
	}
	return nil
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

func formatDuplicates(list []*store.Person) string {
	parts := make([]string, 0, len(list))
	for _, p := range list {
		parts = append(parts, fmt.Sprintf("%s(%s)", p.Name, p.ID))
	}
	return strings.Join(parts, "、")
}

func defaultString(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func nowDay() string {
	return time.Now().Format("2006-01-02")
}

// normDate 校验并归一化日期，与网页端 normDate 同口径：
// 用 time.Parse 把「格式对但日子不存在」的输入一起拒掉，并把 1990-1-1 补成 1990-01-01。
func normDate(field, v string) (string, error) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", nil
	}
	for _, layout := range []string{"2006-01-02", "2006-1-2"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("%s 不是有效日期，应为 YYYY-MM-DD（如 2026-03-01）", field)
}

// normStamp 允许日期或带时间尾巴，按命中的形状原样回写（只补零、不改长度）。
func normStamp(field, v string) (string, error) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", nil
	}
	for _, shape := range []struct{ in, out string }{
		{"2006-01-02T15:04:05", "2006-01-02T15:04:05"},
		{"2006-1-2T15:04:05", "2006-01-02T15:04:05"},
		{"2006-01-02T15:04", "2006-01-02T15:04"},
		{"2006-1-2T15:04", "2006-01-02T15:04"},
		{"2006-01-02", "2006-01-02"},
		{"2006-1-2", "2006-01-02"},
	} {
		if t, err := time.Parse(shape.in, s); err == nil {
			return t.Format(shape.out), nil
		}
	}
	return "", fmt.Errorf("%s 不是有效时间，应为 YYYY-MM-DD 或 YYYY-MM-DDTHH:MM:SS", field)
}

func oneOf(field, v string, allowed ...string) error {
	if v == "" {
		return nil
	}
	for _, a := range allowed {
		if a == v {
			return nil
		}
	}
	return fmt.Errorf("%s 只能是 %s", field, strings.Join(allowed, " / "))
}

func positiveFen(field string, n int) error {
	if n <= 0 {
		return fmt.Errorf("%s 必须大于 0", field)
	}
	return nil
}

func normGender(v string) (string, error) {
	switch g := strings.ToUpper(strings.TrimSpace(v)); g {
	case "男":
		return "M", nil
	case "女":
		return "F", nil
	default:
		return g, oneOf("gender", g, "M", "F")
	}
}
