package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/qiansi/app/internal/lunar"
)

// ===== Settings =====

func (s *Store) SettingGet(ctx context.Context, key string) (string, error) {
	var v string
	err := s.CurrentDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func (s *Store) SettingSet(ctx context.Context, key, value string) error {
	_, err := s.CurrentDB().ExecContext(ctx,
		"INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, value)
	return err
}

func (s *Store) SettingAll(ctx context.Context) (map[string]string, error) {
	rows, err := s.CurrentDB().QueryContext(ctx, "SELECT key,value FROM settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

// ===== People =====

type Person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// FamilyName/GivenName 保留 vCard 的姓/名结构，显示顺序由 ComposeName 决定
	FamilyName         string `json:"family_name,omitempty"`
	GivenName          string `json:"given_name,omitempty"`
	Nickname           string `json:"nickname,omitempty"`
	Gender             string `json:"gender,omitempty"`
	Birthday           string `json:"birthday,omitempty"`
	BirthdayIsLunar    bool   `json:"birthday_is_lunar"`
	AvatarAttachmentID string `json:"avatar_attachment_id,omitempty"`
	Phone              string `json:"phone,omitempty"`
	Wechat             string `json:"wechat,omitempty"`
	Location           string `json:"location,omitempty"`
	Notes              string `json:"notes,omitempty"`
	Grade              int    `json:"grade"`
	Archived           bool   `json:"archived"`
	XAbUID             string `json:"x_abuid,omitempty"`
	CreatedAt          string `json:"created_at"`
	UpdatedAt          string `json:"updated_at"`
	// CategoryIDs 只用于写入（PUT 是整行覆盖，缺省即清空圈子）；
	// Categories 只用于读取，带颜色供列表胶囊与图谱拼色。
	CategoryIDs []int             `json:"category_ids,omitempty"`
	Categories  []*PersonCategory `json:"categories,omitempty"`
	Intimacy    *int              `json:"intimacy,omitempty"`
	// BirthdayAnniversaryID 指向由生日自动生成的纪念日，为空表示尚未生成。
	BirthdayAnniversaryID string `json:"birthday_anniversary_id,omitempty"`
	// IntroducedByPersonID 认识来源：通过谁认识此人；空串表示与我直接认识。
	// 引荐人链沿这一列自引用串成，关系图上用它还原「我—…—TA」的认识路径。
	IntroducedByPersonID string `json:"introduced_by_person_id,omitempty"`
	// IntroducedByName 只用于读取，PersonGet 时带出引荐人姓名。
	IntroducedByName string `json:"introduced_by_name,omitempty"`
	// Stats 是按人的往来小结（随出去/收到/净额/最近接触），只用于读取。
	// 指针 + omitempty：没有过任何礼金往来的人不带这个字段，
	// 人物列表一页 60 人也不会凭空多出一堆零值对象。
	Stats *PersonStats `json:"stats,omitempty"`
}

// ErrIntroMissing 引荐人指向了不存在的人。
var ErrIntroMissing = errors.New("引荐人不存在")

// ErrIntroCycle 引荐人链回到了自己（含直接选自己）。
var ErrIntroCycle = errors.New("引荐人不能形成循环，也不能是自己")

// checkIntroducer 校验引荐人：可空；非空时必须存在，且沿链不能回到 personID 自身。
func (s *Store) checkIntroducer(ctx context.Context, personID, introID string) error {
	introID = strings.TrimSpace(introID)
	if introID == "" {
		return nil
	}
	// personID 预置进 seen：新建时本人尚不存在，但若客户端把引荐人填成本人 ID 也在这拦住。
	seen := map[string]bool{personID: true}
	cur := introID
	for {
		if seen[cur] {
			return ErrIntroCycle
		}
		var next sql.NullString
		err := s.CurrentDB().QueryRowContext(ctx, "SELECT introduced_by_person_id FROM people WHERE id=?", cur).Scan(&next)
		if err == sql.ErrNoRows {
			return ErrIntroMissing
		}
		if err != nil {
			return err
		}
		seen[cur] = true
		if !next.Valid || next.String == "" {
			return nil
		}
		cur = next.String
	}
}

func (s *Store) PersonCreate(ctx context.Context, p *Person) error {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if err := s.checkIntroducer(ctx, p.ID, p.IntroducedByPersonID); err != nil {
		return err
	}
	p.CreatedAt = nowUTC()
	p.UpdatedAt = p.CreatedAt
	_, err := s.CurrentDB().ExecContext(ctx, `INSERT INTO people(id,name,family_name,given_name,nickname,gender,birthday,birthday_is_lunar,avatar_attachment_id,phone,wechat,location,notes,grade,archived,x_abuid,created_at,updated_at,introduced_by_person_id)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Name, p.FamilyName, p.GivenName, p.Nickname, p.Gender, p.Birthday, p.BirthdayIsLunar, p.AvatarAttachmentID,
		p.Phone, p.Wechat, p.Location, p.Notes, p.Grade, p.Archived, p.XAbUID, p.CreatedAt, p.UpdatedAt, nullableString(p.IntroducedByPersonID))
	if err != nil {
		return err
	}
	return s.replacePersonCategories(ctx, p.ID, p.CategoryIDs)
}

func (s *Store) PersonUpdate(ctx context.Context, p *Person) error {
	if err := s.checkIntroducer(ctx, p.ID, p.IntroducedByPersonID); err != nil {
		return err
	}
	p.UpdatedAt = nowUTC()
	// deleted_at IS NULL：改一个已经在回收站里的人当作不存在，
	// 否则另一个标签页里的旧表单会「保存成功」却什么都看不见。
	if err := execOne(ctx, s.CurrentDB(), `UPDATE people SET name=?,family_name=?,given_name=?,nickname=?,gender=?,birthday=?,birthday_is_lunar=?,avatar_attachment_id=?,phone=?,wechat=?,location=?,notes=?,grade=?,archived=?,x_abuid=?,updated_at=?,introduced_by_person_id=? WHERE id=? AND deleted_at IS NULL`,
		p.Name, p.FamilyName, p.GivenName, p.Nickname, p.Gender, p.Birthday, p.BirthdayIsLunar, p.AvatarAttachmentID,
		p.Phone, p.Wechat, p.Location, p.Notes, p.Grade, p.Archived, p.XAbUID, p.UpdatedAt, nullableString(p.IntroducedByPersonID), p.ID); err != nil {
		return err
	}
	return s.replacePersonCategories(ctx, p.ID, p.CategoryIDs)
}

// nullableString 把空串落成 SQL NULL，避免引荐人列存进无意义的 ”。
func nullableString(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

// replacePersonCategories 用 ids 整体替换一个人的圈子（PUT 是整行覆盖，圈子同样按覆盖处理）。
// 不用 INSERT OR IGNORE：不存在的 category_id 会被静默吞掉，前端显示成功、
// 数据却没变。交给外键约束报错，API 层翻成 400。
func (s *Store) replacePersonCategories(ctx context.Context, personID string, ids []int) error {
	if _, err := s.CurrentDB().ExecContext(ctx, "DELETE FROM person_categories WHERE person_id=?", personID); err != nil {
		return err
	}
	for _, id := range dedupeInts(ids) {
		if _, err := s.CurrentDB().ExecContext(ctx, "INSERT INTO person_categories(person_id,category_id) VALUES(?,?)", personID, id); err != nil {
			return err
		}
	}
	return nil
}

// PersonCategory 是读路径上挂在人身上的圈子，带颜色供列表胶囊与图谱拼色。
type PersonCategory struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// categoriesFor 一次取回一批人的圈子。没有并进主查询的 JOIN：
// 多对多之后一人出多行，主查询的 LIMIT/OFFSET 会按行数分页，每页人数就错了。
// 排序固定按 sort_order/name，拼色的分段顺序才不会随查询而变。
func (s *Store) categoriesFor(ctx context.Context, ids []string) (map[string][]*PersonCategory, error) {
	out := map[string][]*PersonCategory{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.CurrentDB().QueryContext(ctx, `SELECT g.person_id,c.id,c.name,c.color
FROM person_categories g JOIN categories c ON c.id=g.category_id
WHERE g.person_id IN (`+ph+`) ORDER BY c.sort_order,c.name,c.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		c := &PersonCategory{}
		if err := rows.Scan(&pid, &c.ID, &c.Name, &c.Color); err != nil {
			return nil, err
		}
		out[pid] = append(out[pid], c)
	}
	return out, rows.Err()
}

// attachCategories 给一组人补上圈子。
func (s *Store) attachCategories(ctx context.Context, list []*Person) error {
	ids := make([]string, len(list))
	for i, p := range list {
		ids[i] = p.ID
	}
	m, err := s.categoriesFor(ctx, ids)
	if err != nil {
		return err
	}
	for _, p := range list {
		p.Categories = m[p.ID]
	}
	return nil
}

// ===== 按人的往来小结 =====

// PersonStats 回答的是「上次我在这人身上随了多少，这次该回多少」：
// 随出去的礼金、收到的礼金、净额，以及最近一次接触是哪天。
//
// 只计 kind='gift'：借还（loan）有自己的未结口径（见 unsettledBalanceSQL），
// 花销（expense）多是饭钱车费，跟「人情往来」不同一本账，混进来会让
// 「我该回多少」凭空冒出一堆数字。
type PersonStats struct {
	GiftOutFen  int    `json:"gift_out_fen"`
	GiftInFen   int    `json:"gift_in_fen"`
	NetFen      int    `json:"net_fen"`
	LastContact string `json:"last_contact,omitempty"`
	// 见面口径只看「算见面」的往来（事件类型可关，无类型一律算），
	// LastContact 则是往来/对话/记账三者取最晚，两者不是一回事。
	MeetingCount      int    `json:"meeting_count"`
	LastMeeting       string `json:"last_meeting,omitempty"`
	AvgMeetingGapDays int    `json:"avg_meeting_gap_days,omitempty"`
}

// PersonStatsFor 一次算出一批人的往来小结。
//
// 聚合不带 id 过滤：三张表本来就要整表分组才能算出每人合计，把 id 列表塞进
// IN 只会多出一倍占位符（一页 60 人 × 6 处 = 360 个参数），而「清空全部」那条
// 路径一次传入所有人，参数还会顶到 SQLite 的上限直接报错。改成算完再在 Go 里
// 挑要的那几个 id。
func (s *Store) PersonStatsFor(ctx context.Context, ids []string) (map[string]*PersonStats, error) {
	out := map[string]*PersonStats{}
	if len(ids) == 0 {
		return out, nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	rows, err := s.CurrentDB().QueryContext(ctx, `WITH gift AS (
  SELECT person_id,
         SUM(CASE WHEN direction='out' THEN amount_fen ELSE 0 END) AS out_fen,
         SUM(CASE WHEN direction='in'  THEN amount_fen ELSE 0 END) AS in_fen
  FROM live_transactions WHERE kind='gift' GROUP BY person_id),
contact AS (
  SELECT person_id, MAX(d) AS d FROM (
    SELECT person_id, substr(occurred_at,1,10) AS d FROM live_transactions
    UNION ALL SELECT person_id, substr(said_at,1,10) FROM live_memos
    UNION ALL SELECT ep.person_id, substr(e.event_date,1,10) FROM event_participants ep JOIN live_events e ON e.id=ep.event_id
  ) WHERE d <> '' GROUP BY person_id),
`+meetingStatsCTE()+`
SELECT p.id, COALESCE(gift.out_fen,0), COALESCE(gift.in_fen,0), COALESCE(contact.d,''),
  COALESCE(m.cnt,0), COALESCE(m.first_d,''), COALESCE(m.last_d,'')
FROM live_people p LEFT JOIN gift ON gift.person_id=p.id LEFT JOIN contact ON contact.person_id=p.id
  LEFT JOIN meeting m ON m.person_id=p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, last, firstD, lastD string
		st := &PersonStats{}
		if err := rows.Scan(&id, &st.GiftOutFen, &st.GiftInFen, &last,
			&st.MeetingCount, &firstD, &lastD); err != nil {
			return nil, err
		}
		if !want[id] {
			continue
		}
		st.NetFen = st.GiftOutFen - st.GiftInFen
		st.LastContact = last
		st.LastMeeting = lastD
		st.AvgMeetingGapDays = avgMeetingGapDays(firstD, lastD, st.MeetingCount)
		out[id] = st
	}
	return out, rows.Err()
}

// attachStats 给一组人补上往来小结。全无记录的人留 nil，不占卡片一行。
func (s *Store) attachStats(ctx context.Context, list []*Person) error {
	ids := make([]string, len(list))
	for i, p := range list {
		ids[i] = p.ID
	}
	m, err := s.PersonStatsFor(ctx, ids)
	if err != nil {
		return err
	}
	for _, p := range list {
		if st := m[p.ID]; st != nil && (st.GiftOutFen != 0 || st.GiftInFen != 0 || st.LastContact != "" || st.MeetingCount != 0) {
			p.Stats = st
		}
	}
	return nil
}

// TagsFor 批量取一批人身上的标签，关系图用它一次性带出标签做筛选，
// 避免前端逐人请求 /taggings/of。
func (s *Store) TagsFor(ctx context.Context, ids []string) (map[string][]*Tag, error) {
	out := map[string][]*Tag{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.CurrentDB().QueryContext(ctx, `SELECT g.target_id,t.id,t.name,t.color
FROM taggings g JOIN tags t ON t.id=g.tag_id
WHERE g.target_type='person' AND g.target_id IN (`+ph+`) ORDER BY t.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		t := &Tag{}
		if err := rows.Scan(&pid, &t.ID, &t.Name, &t.Color); err != nil {
			return nil, err
		}
		out[pid] = append(out[pid], t)
	}
	return out, rows.Err()
}

// dedupeInts 去掉 0 与重复值：前端用 0 表示「未归入圈子」。
func dedupeInts(ids []int) []int {
	out := []int{}
	seen := map[int]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// PersonUpdateNameParts 只更新姓名三件套（显示名/姓/名），
// 供 vCard 重导入时按 X-ABUID 匹配回填，不触碰用户在应用内维护的其他字段。
//
// 这里刻意不用 execOne：id 来自同一批导入开头读出的人物列表，中间被并发删除属于
// 正常现象，报 ErrNoRows 会让整份 vcf 停在半路，而导入侧本就按「命中即回填」计数。
func (s *Store) PersonUpdateNameParts(ctx context.Context, id, name, familyName, givenName string) error {
	_, err := s.CurrentDB().ExecContext(ctx,
		"UPDATE people SET name=?,family_name=?,given_name=?,updated_at=? WHERE id=?",
		name, familyName, givenName, nowUTC(), id)
	return err
}

// ComposeName 由姓/名拼出显示名：含中文按「姓+名」（中文习惯姓在前），
// 纯西文按「名 姓」（Western 习惯）。只有其一则直接用那个。
func ComposeName(family, given string) string {
	switch {
	case family != "" && given != "":
		if hasHan(family + given) {
			return family + given
		}
		return given + " " + family
	case family != "":
		return family
	default:
		return given
	}
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// PersonDelete 把联系人收进回收站：只置 deleted_at，不碰任何关联记录。
// 他名下的往来/对话/账目靠 live_* 视图一起消失，恢复时把标记清空就全回来了。
// 真删除走 PersonPurge（回收站里的「彻底删除」）。
func (s *Store) PersonDelete(ctx context.Context, id string) error {
	return execOne(ctx, s.CurrentDB(), "UPDATE people SET deleted_at=? WHERE id=? AND deleted_at IS NULL", nowUTC(), id)
}

// PersonPurge 真删除一个人。他的头像文件由 API 层负责删，这里只清行。
// 外键级联会带走自定义字段、参与人、关系边、账目、纪念日与亲密度快照——
// 这一步不可逆，调用方必须已经让用户确认过。
func (s *Store) PersonPurge(ctx context.Context, id string) error {
	// memos/reminders 的外键是 ON DELETE SET NULL 而非 CASCADE：人删掉后
	// 这两类行会以「无归属」状态重新出现在列表里（live 视图只在人存在且
	// 已回收时隐藏它们）。taggings 对 people 没有外键。三样都得显式随人删。
	tx, err := s.CurrentDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		"DELETE FROM memos WHERE person_id=?",
		"DELETE FROM reminders WHERE person_id=?",
		"DELETE FROM taggings WHERE target_type='person' AND target_id=?",
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	if err := execOne(ctx, tx, "DELETE FROM people WHERE id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

// PersonDetachAttachments 返回该人物的附件列表，并把引用清空。
// 磁盘文件由调用方（API 层）删除——store 不碰文件系统。
func (s *Store) PersonDetachAttachments(ctx context.Context, id string) ([]*Attachment, error) {
	atts, err := s.AttachmentsOf(ctx, "person", id)
	if err != nil {
		return nil, err
	}
	if _, err := s.CurrentDB().ExecContext(ctx, "UPDATE people SET avatar_attachment_id=NULL WHERE id=?", id); err != nil {
		return nil, err
	}
	return atts, nil
}

// Duplicates 找出可能与给定人物重复的记录：同名，或电话/微信相同。
// excludeID 用于编辑时排除自己。
func (s *Store) PersonDuplicates(ctx context.Context, name, phone, wechat, excludeID string) ([]*Person, error) {
	name = strings.TrimSpace(name)
	if name == "" && strings.TrimSpace(phone) == "" && strings.TrimSpace(wechat) == "" {
		return []*Person{}, nil
	}
	var conds []string
	var args []any
	if name != "" {
		conds = append(conds, "(p.name=? OR p.nickname=?)")
		args = append(args, name, name)
	}
	for _, col := range []string{"phone", "wechat"} {
		v := ""
		if col == "phone" {
			v = strings.TrimSpace(phone)
		} else {
			v = strings.TrimSpace(wechat)
		}
		if v != "" {
			conds = append(conds, "p."+col+"=?")
			args = append(args, v)
		}
	}
	if len(conds) == 0 {
		return []*Person{}, nil
	}
	q := `SELECT p.id,p.name,p.nickname,p.phone,p.wechat,p.grade,p.archived
FROM live_people p WHERE (` + strings.Join(conds, " OR ") + ")"
	if excludeID != "" {
		q += " AND p.id<>?"
		args = append(args, excludeID)
	}
	q += " ORDER BY p.updated_at DESC LIMIT 10"
	rows, err := s.CurrentDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Person{}
	for rows.Next() {
		p := &Person{}
		var nick, ph, wc sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &nick, &ph, &wc, &p.Grade, &p.Archived); err != nil {
			return nil, err
		}
		if nick.Valid {
			p.Nickname = nick.String
		}
		if ph.Valid {
			p.Phone = ph.String
		}
		if wc.Valid {
			p.Wechat = wc.String
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachCategories(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// ErrMergeSamePerson 是「把一个人合并进他自己」的用法错误。
// 导出成哨兵，API 层才能把它和真正的库故障分开：前者是 400，后者走 writeStoreErr。
var ErrMergeSamePerson = errors.New("需要两个不同的联系人")

// PersonMerge 把 source 的关联数据全部迁到 target，然后删除 source。
// 迁移范围：事件参与人、备忘、交易、纪念日、提醒、标签、圈子、自定义字段、关系的两端、附件与头像指针。
// 事件参与人用 INSERT OR IGNORE，避免同一事件里出现重复条目。
// source 的生日纪念日不迁移（它代表 source 自身的生日，而 birthday 字段留在 target 不变），
// 合并完成后按 target 自己的生日重新同步一次。
func (s *Store) PersonMerge(ctx context.Context, sourceID, targetID string) error {
	if sourceID == "" || targetID == "" || sourceID == targetID {
		return ErrMergeSamePerson
	}
	// target 必须真的存在。不查的话，对着一个已经不存在的 id 合并，
	// 下面每一步都是 0 行，最后还回一句「合并成功」——
	// 用户以为自己整理好了数据，其实什么都没发生（来源是允许 0 行的：
	// 那本来就是「把这条并进来」的语义）。
	// 走 live_people：回收站里的人同样不接受合并。
	var n int
	if err := s.CurrentDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM live_people WHERE id=?", targetID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	// 引荐人重定向要特殊处理 target 自己：target 原本若通过 source 认识，
	// source 一删这条链就断了，提前把 source 的引荐人续给 target；
	// 若 source 的引荐人恰好是 target（两人互指），只能置空，避免留自环。
	var srcIntro sql.NullString
	if err := s.CurrentDB().QueryRowContext(ctx, "SELECT introduced_by_person_id FROM people WHERE id=?", sourceID).Scan(&srcIntro); err != nil && err != sql.ErrNoRows {
		return err
	}
	var targetIntro any
	if srcIntro.Valid && srcIntro.String != targetID {
		targetIntro = srcIntro.String
	}
	tx, err := s.CurrentDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	steps := []struct {
		sql  string
		args []any
	}{
		// 先处理 target 自身的引荐人（仅当它原本指向 source）
		{"UPDATE people SET introduced_by_person_id=? WHERE id=? AND introduced_by_person_id=?", []any{targetIntro, targetID, sourceID}},
		// 其余指向 source 的人改指 target（target 行已在上一步处理完，排除掉）
		{"UPDATE people SET introduced_by_person_id=? WHERE introduced_by_person_id=? AND id<>?", []any{targetID, sourceID, targetID}},
		{"INSERT OR IGNORE INTO event_participants(event_id,person_id) SELECT event_id,? FROM event_participants WHERE person_id=?", []any{targetID, sourceID}},
		{"UPDATE memos SET person_id=? WHERE person_id=?", []any{targetID, sourceID}},
		{"UPDATE transactions SET person_id=? WHERE person_id=?", []any{targetID, sourceID}},
		// 联系打卡与亲密度快照并过去（都按 (person, day) 幂等）：
		// 打卡是节奏的锚点，丢了会让合并后的人「上次联系」凭空回退、立刻被派生待办
		{"INSERT OR IGNORE INTO contact_checkins(person_id,day,created_at) SELECT ?,day,created_at FROM contact_checkins WHERE person_id=?", []any{targetID, sourceID}},
		{"INSERT OR IGNORE INTO intimacy_snapshots(person_id,day,score) SELECT ?,day,score FROM intimacy_snapshots WHERE person_id=?", []any{targetID, sourceID}},
		// 生日纪念日跟着 source 的 birthday 走，而 birthday 不参与合并，先删掉避免与 target 的重复提醒
		{"DELETE FROM anniversaries WHERE source='birthday' AND (person_id=? OR id=(SELECT birthday_anniversary_id FROM people WHERE id=?))", []any{sourceID, sourceID}},
		{"UPDATE anniversaries SET person_id=? WHERE person_id=?", []any{targetID, sourceID}},
		{"UPDATE reminders SET person_id=? WHERE person_id=?", []any{targetID, sourceID}},
		{"UPDATE OR IGNORE taggings SET target_id=? WHERE target_type='person' AND target_id=?", []any{targetID, sourceID}},
		// 圈子可多个，交并集：target 已有的组合靠 OR IGNORE 跳过
		{"INSERT OR IGNORE INTO person_categories(person_id,category_id) SELECT ?,category_id FROM person_categories WHERE person_id=?", []any{targetID, sourceID}},
		{"UPDATE person_fields SET person_id=? WHERE person_id=?", []any{targetID, sourceID}},
		// 附件（头像文件）跟着人走：行改挂 target 名下。磁盘文件不搬——
		// 前端存的 avatar_attachment_id 就是 /uploads/ 路径，与 entity_id 无关；
		// 文件最终由彻底删除 target 时统一清掉，与「换头像只清指针、文件留到 purge」同口径。
		// 少了这一步，source 的附件行会在合并后悬空（表上没有外键），文件永远没人收。
		{"UPDATE attachments SET entity_id=? WHERE entity_type='person' AND entity_id=?", []any{targetID, sourceID}},
		// 头像指针：target 自己有的不动；没有才继承 source 的（URL 仍然有效）
		{"UPDATE people SET avatar_attachment_id=(SELECT avatar_attachment_id FROM people WHERE id=?) WHERE id=? AND (avatar_attachment_id IS NULL OR avatar_attachment_id='')", []any{sourceID, targetID}},
		{"UPDATE OR IGNORE relationships SET from_person_id=? WHERE from_person_id=?", []any{targetID, sourceID}},
		{"UPDATE OR IGNORE relationships SET to_person_id=? WHERE to_person_id=?", []any{targetID, sourceID}},
		{"DELETE FROM relationships WHERE from_person_id=? OR to_person_id=?", []any{sourceID, sourceID}},
		{"DELETE FROM event_participants WHERE person_id=?", []any{sourceID}},
		{"DELETE FROM taggings WHERE target_type='person' AND target_id=?", []any{sourceID}},
		{"DELETE FROM person_categories WHERE person_id=?", []any{sourceID}},
		{"DELETE FROM people WHERE id=?", []any{sourceID}},
	}
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st.sql, st.args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 合并后 target 的生日关联可能失效（例如 target 只有 birthday 却从未生成纪念日），
	// 按 target 自身的生日补同步。必须在提交之后：Sync 走独立连接，
	// 而单连接池下未提交的事务会与之互等。
	t, err := s.PersonGet(ctx, targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil // target 本就不存在，前面的语句都是 0 行
		}
		return err
	}
	return s.SyncBirthdayAnniversary(ctx, t)
}

// SyncBirthdayAnniversary 让「人物生日」与「纪念日」保持双向一致，
// 否则 people.birthday 只是一个孤立字段，永远不会进入提醒与建议。
//
// - 有生日：创建或更新一条 source='birthday' 的纪念日，并回写 people.birthday_anniversary_id
// - 无生日：删除此前自动生成的纪念日，避免留下幽灵提醒
//
// 查找只认回收站外的行：生日提醒被删进回收站后，改生日不该去改写回收站里
// 那条的内容（恢复出来就不是当初删掉的值），而是另起一条新的；
// 回收站里的旧生日行同时清掉，恢复时才不会撞出两条生日提醒。
// DELETE/UPDATE/INSERT 三步包在一个事务里，中断不会留下半套指针。
func (s *Store) SyncBirthdayAnniversary(ctx context.Context, p *Person) error {
	if p == nil || p.ID == "" {
		return nil
	}
	tx, err := s.CurrentDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if strings.TrimSpace(p.Birthday) == "" {
		if p.BirthdayAnniversaryID != "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM anniversaries WHERE id=? AND source='birthday'", p.BirthdayAnniversaryID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE people SET birthday_anniversary_id=NULL WHERE id=?", p.ID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		p.BirthdayAnniversaryID = ""
		return nil
	}

	// 优先复用已登记的关联纪念日，但只认回收站外的行——被用户删掉的提醒
	// 不该因为改个生日而复活；指针失效时再按来源找一条回收站外的。
	annivID := ""
	if p.BirthdayAnniversaryID != "" {
		var n int
		_ = tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM anniversaries WHERE id=? AND deleted_at IS NULL", p.BirthdayAnniversaryID).Scan(&n)
		if n > 0 {
			annivID = p.BirthdayAnniversaryID
		}
	}
	if annivID == "" {
		var found sql.NullString
		_ = tx.QueryRowContext(ctx,
			"SELECT id FROM anniversaries WHERE person_id=? AND source='birthday' AND deleted_at IS NULL ORDER BY created_at LIMIT 1", p.ID).Scan(&found)
		if found.Valid && found.String != "" {
			annivID = found.String
		}
	}

	anniversaryDate := p.Birthday
	if p.BirthdayIsLunar {
		solar := lunar.ParseDate(p.Birthday)
		lunarDate, ok := lunar.SolarToLunarDate(solar)
		if !ok {
			return errors.New("农历生日必须是有效的公历日期，且暂不支持闰月")
		}
		anniversaryDate = lunarDate.String()
	}

	title := p.Name + "的生日"
	if annivID != "" {
		if _, err := tx.ExecContext(ctx,
			"UPDATE anniversaries SET person_id=?,title=?,date=?,is_lunar=?,repeat_yearly=1 WHERE id=?",
			p.ID, title, anniversaryDate, p.BirthdayIsLunar, annivID); err != nil {
			return err
		}
	} else {
		// 回收站里可能躺着旧的生日行（改生日前刚删过提醒）：
		// 它是自动派生的记录，没有独立保留价值，清掉以免恢复时撞出重复
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM anniversaries WHERE person_id=? AND source='birthday' AND deleted_at IS NOT NULL", p.ID); err != nil {
			return err
		}
		annivID = uuid.NewString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO anniversaries(id,person_id,title,date,is_lunar,repeat_yearly,remind_days,created_at,source)
VALUES(?,?,?,?,?,1,'7,3,1,0',?, 'birthday')`,
			annivID, p.ID, title, anniversaryDate, p.BirthdayIsLunar, nowUTC()); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE people SET birthday_anniversary_id=? WHERE id=?", annivID, p.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	p.BirthdayAnniversaryID = annivID
	return nil
}

func (s *Store) PersonGet(ctx context.Context, id string) (*Person, error) {
	row := s.CurrentDB().QueryRowContext(ctx, `SELECT p.id,p.name,p.family_name,p.given_name,p.nickname,p.gender,p.birthday,p.birthday_is_lunar,p.avatar_attachment_id,p.phone,p.wechat,p.location,p.notes,p.grade,p.archived,p.x_abuid,p.created_at,p.updated_at,p.birthday_anniversary_id,p.introduced_by_person_id,
(SELECT pi.name FROM live_people pi WHERE pi.id=p.introduced_by_person_id)
FROM live_people p WHERE p.id=?`, id)
	p := &Person{}
	var grade int
	var birthdayAnniv sql.NullString
	// 删除头像时 PersonDetachAttachments 会把该列写成 NULL，不能用裸 string 扫。
	var avatar sql.NullString
	var intro, introName sql.NullString
	if err := row.Scan(&p.ID, &p.Name, &p.FamilyName, &p.GivenName, &p.Nickname, &p.Gender, &p.Birthday, &p.BirthdayIsLunar, &avatar,
		&p.Phone, &p.Wechat, &p.Location, &p.Notes, &grade, &p.Archived, &p.XAbUID, &p.CreatedAt, &p.UpdatedAt, &birthdayAnniv, &intro, &introName); err != nil {
		return nil, err
	}
	p.Grade = grade
	p.AvatarAttachmentID = avatar.String
	if birthdayAnniv.Valid {
		p.BirthdayAnniversaryID = birthdayAnniv.String
	}
	if intro.Valid {
		p.IntroducedByPersonID = intro.String
	}
	if introName.Valid {
		p.IntroducedByName = introName.String
	}
	if err := s.attachCategories(ctx, []*Person{p}); err != nil {
		return nil, err
	}
	if err := s.attachStats(ctx, []*Person{p}); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) PersonList(ctx context.Context, q string, categoryID, grade int, archived bool, tagID int, limit, offset int) ([]*Person, error) {
	return s.queryPeople(ctx, PeopleFilter{Q: q, CategoryID: categoryID, Grade: grade, TagID: tagID}, archived, false, limit, offset)
}

// PeopleFilter 人物列表的筛选条件，零值表示这一维度不限。
// 用结构体而不是继续加位置参数：调用点太多，加一维就要全改一遍。
type PeopleFilter struct {
	Q          string
	CategoryID int
	Grade      int
	TagID      int
	Gender     string // M / F，"none" 表示只看没填的，空表示不限
	// Sort 改变排序口径：目前只认 "frequent"——按见面次数从多到少，
	// 供选人控件用（越常来往的越靠前）。空值保持默认的 grade + 更新时间。
	Sort string
}

// PersonListBy 按 PeopleFilter 查询，供列表页使用。归档态用两个布尔表达：
// includeArchived 把归档的人混进结果，onlyArchived 则翻转成「只看归档的人」——
// 对应列表页的「联系人 / 已归档」两个视图。
func (s *Store) PersonListBy(ctx context.Context, f PeopleFilter, includeArchived, onlyArchived bool, limit, offset int) ([]*Person, error) {
	return s.queryPeople(ctx, f, includeArchived, onlyArchived, limit, offset)
}

func (s *Store) queryPeople(ctx context.Context, f PeopleFilter, includeArchived, onlyArchived bool, limit, offset int) ([]*Person, error) {
	if limit <= 0 {
		limit = 50
	}
	var cond []string
	var args []any
	cond = append(cond, "1=1")
	switch {
	case onlyArchived:
		cond = append(cond, "p.archived=1")
	case !includeArchived:
		cond = append(cond, "p.archived=0")
	}
	if f.Q != "" {
		cond = append(cond, "(p.name LIKE ? ESCAPE '\\' OR p.nickname LIKE ? ESCAPE '\\' OR p.notes LIKE ? ESCAPE '\\')")
		like := likePattern(f.Q)
		args = append(args, like, like, like)
	}
	if f.CategoryID > 0 {
		cond = append(cond, "p.id IN (SELECT person_id FROM person_categories WHERE category_id=?)")
		args = append(args, f.CategoryID)
	}
	if f.Grade > 0 {
		cond = append(cond, "p.grade=?")
		args = append(args, f.Grade)
	}
	if f.TagID > 0 {
		cond = append(cond, "p.id IN (SELECT target_id FROM taggings WHERE tag_id=? AND target_type='person')")
		args = append(args, f.TagID)
	}
	switch f.Gender {
	case "M", "F":
		cond = append(cond, "p.gender=?")
		args = append(args, f.Gender)
	case "none":
		cond = append(cond, "(p.gender IS NULL OR p.gender='')")
	}
	where := strings.Join(cond, " AND ")
	// frequent 排序把见面次数聚合当子查询 JOIN 进来：选人控件按「越常来往
	// 越靠前」排，没往来的人 COALESCE 成 0 沉底，同次数再按 grade、更新时间。
	// 圈子不在这个查询里取：多对多之后 JOIN 会一人出多行，
	// 下面的 LIMIT/OFFSET 是按行分页的，每页人数就会被圈子数压掉。改成取完当页再批量补。
	from := "FROM live_people p"
	order := "ORDER BY p.grade DESC, p.updated_at DESC"
	if f.Sort == "frequent" {
		from = "FROM live_people p LEFT JOIN (" + meetingAggSQL() + ") m ON m.person_id=p.id"
		order = "ORDER BY COALESCE(m.cnt,0) DESC, p.grade DESC, p.updated_at DESC"
	}
	query := fmt.Sprintf(`SELECT p.id,p.name,p.family_name,p.given_name,p.nickname,p.gender,p.birthday,p.birthday_is_lunar,p.avatar_attachment_id,p.phone,p.wechat,p.location,p.notes,p.grade,p.archived,p.x_abuid,p.created_at,p.updated_at,p.introduced_by_person_id
%s
WHERE %s %s LIMIT ? OFFSET ?`, from, where, order)
	args = append(args, limit, offset)
	rows, err := s.CurrentDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*Person{}
	for rows.Next() {
		p := &Person{}
		var grade int
		var avatar sql.NullString
		var intro sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &p.FamilyName, &p.GivenName, &p.Nickname, &p.Gender, &p.Birthday, &p.BirthdayIsLunar, &avatar,
			&p.Phone, &p.Wechat, &p.Location, &p.Notes, &grade, &p.Archived, &p.XAbUID, &p.CreatedAt, &p.UpdatedAt, &intro); err != nil {
			return nil, err
		}
		p.Grade = grade
		p.AvatarAttachmentID = avatar.String
		if intro.Valid {
			p.IntroducedByPersonID = intro.String
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachCategories(ctx, list); err != nil {
		return nil, err
	}
	if err := s.attachStats(ctx, list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) PersonCount(ctx context.Context) (int, error) {
	var n int
	err := s.CurrentDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM live_people WHERE archived=0").Scan(&n)
	return n, err
}

// ===== PersonFields =====

type PersonField struct {
	ID        string `json:"id"`
	PersonID  string `json:"person_id"`
	Label     string `json:"label"`
	Value     string `json:"value"`
	SortOrder int    `json:"sort_order"`
}

func (s *Store) PersonFieldList(ctx context.Context, personID string) ([]*PersonField, error) {
	rows, err := s.CurrentDB().QueryContext(ctx, "SELECT id,person_id,label,value,sort_order FROM person_fields WHERE person_id=? ORDER BY sort_order,label", personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*PersonField{}
	for rows.Next() {
		f := &PersonField{}
		if err := rows.Scan(&f.ID, &f.PersonID, &f.Label, &f.Value, &f.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

func (s *Store) PersonFieldUpsert(ctx context.Context, f *PersonField) error {
	if f.ID == "" {
		f.ID = uuid.NewString()
	}
	_, err := s.CurrentDB().ExecContext(ctx,
		"INSERT INTO person_fields(id,person_id,label,value,sort_order) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET label=excluded.label,value=excluded.value,sort_order=excluded.sort_order",
		f.ID, f.PersonID, f.Label, f.Value, f.SortOrder)
	return err
}

func (s *Store) PersonFieldDelete(ctx context.Context, id string) error {
	return execOne(ctx, s.CurrentDB(), "DELETE FROM person_fields WHERE id=?", id)
}

// ===== Categories / Tags / EventTypes =====

type Category struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	Icon      string `json:"icon"`
	SortOrder int    `json:"sort_order"`
}

func (s *Store) CategoryList(ctx context.Context) ([]*Category, error) {
	rows, err := s.CurrentDB().QueryContext(ctx, "SELECT id,name,color,icon,sort_order FROM categories ORDER BY sort_order,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*Category{}
	for rows.Next() {
		c := &Category{}
		if err := rows.Scan(&c.ID, &c.Name, &c.Color, &c.Icon, &c.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) CategoryUpsert(ctx context.Context, c *Category) error {
	if c.ID == 0 {
		r, err := s.CurrentDB().ExecContext(ctx, "INSERT INTO categories(name,color,icon,sort_order) VALUES(?,?,?,?)", c.Name, c.Color, c.Icon, c.SortOrder)
		if err != nil {
			return err
		}
		id, _ := r.LastInsertId()
		c.ID = int(id)
		return nil
	}
	return execOne(ctx, s.CurrentDB(), "UPDATE categories SET name=?,color=?,icon=?,sort_order=? WHERE id=?", c.Name, c.Color, c.Icon, c.SortOrder, c.ID)
}

// CategoryDelete 删除圈子。people 侧不再挂列，成员关系由
// person_categories 的 ON DELETE CASCADE 一并清掉。
func (s *Store) CategoryDelete(ctx context.Context, id int) error {
	return execOne(ctx, s.CurrentDB(), "DELETE FROM categories WHERE id=?", id)
}

// PeopleAddCategories 把一批人各加进若干个圈子，只增不减，已在圈子里的跳过。
// ids 里的幽灵 id（选人后被别人删掉）由 JOIN people 自然过滤掉，
// 返回值是真正新增的成员关系条数，供前端提示「其中 N 位原本已在」。
func (s *Store) PeopleAddCategories(ctx context.Context, ids []string, categoryIDs []int) (int, error) {
	ids = dedupeStrings(ids)
	cats := dedupeInts(categoryIDs)
	if len(ids) == 0 || len(cats) == 0 {
		return 0, nil
	}
	tx, err := s.CurrentDB().BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+1)
	added := 0
	for _, cat := range cats {
		args = args[:0]
		args = append(args, cat)
		for _, id := range ids {
			args = append(args, id)
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO person_categories(person_id,category_id)
SELECT p.id,? FROM live_people p WHERE p.id IN (`+ph+`) ON CONFLICT DO NOTHING`, args...)
		if err != nil {
			return 0, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return 0, err
		}
		added += int(n)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return added, nil
}

// PeoplePatchColumn 一列的定向更新。Column 与 EmptyCond 都只能来自服务端白名单
// （见 api 侧 personPatchFields），它们要拼进 SQL 而不是当参数绑定；值一律走占位符。
type PeoplePatchColumn struct {
	Column string
	Value  any
	// EmptyCond 是「这一列还没填」的 SQL 判据，only_empty 时拼进 WHERE。
	// 每列的「没填」不一样：文本列看空串，亲密度看 0 档。
	EmptyCond string
}

// PeoplePatch 只写 cols 里的列，其余列原样保留——PUT 是整行覆盖，批量补一个字段
// 不可能先 GET 再整行 PUT 回来。故意不碰 updated_at：批量刷字段不该把整批人
// 顶到「按更新时间倒序」的人物列表最前面。
//
// only_empty 时要求所有待更新列都没填过才改（多列取 AND），返回值是实际改动人数。
func (s *Store) PeoplePatch(ctx context.Context, ids []string, cols []PeoplePatchColumn, onlyEmpty bool) (int, error) {
	ids = dedupeStrings(ids)
	if len(ids) == 0 || len(cols) == 0 {
		return 0, nil
	}
	sets := make([]string, 0, len(cols))
	args := make([]any, 0, len(cols)+len(ids))
	cond := make([]string, 0, len(cols)+2)
	for _, c := range cols {
		// 列名当不了占位符，白名单外面万一递进一个带引号或空格的串，这里就是最后一道闸
		if !isSQLIdent(c.Column) {
			return 0, fmt.Errorf("非法列名 %q", c.Column)
		}
		sets = append(sets, c.Column+"=?")
		args = append(args, c.Value)
		if onlyEmpty {
			cond = append(cond, "("+c.EmptyCond+")")
		}
	}
	cond = append(cond, "deleted_at IS NULL", "id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")")
	for _, id := range ids {
		args = append(args, id)
	}
	r, err := s.CurrentDB().ExecContext(ctx, "UPDATE people SET "+strings.Join(sets, ",")+" WHERE "+strings.Join(cond, " AND "), args...)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return int(n), err
}

// isSQLIdent 只放行小写字母和下划线组成的列名。
func isSQLIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c == '_') {
			return false
		}
	}
	return true
}

// dedupeStrings 保序去重，并丢掉空串。
func dedupeStrings(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

type Tag struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

func (s *Store) TagList(ctx context.Context) ([]*Tag, error) {
	rows, err := s.CurrentDB().QueryContext(ctx, "SELECT id,name,color FROM tags ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*Tag{}
	for rows.Next() {
		t := &Tag{}
		if err := rows.Scan(&t.ID, &t.Name, &t.Color); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Store) TagUpsert(ctx context.Context, t *Tag) error {
	if t.ID == 0 {
		r, err := s.CurrentDB().ExecContext(ctx, "INSERT INTO tags(name,color) VALUES(?,?)", t.Name, t.Color)
		if err != nil {
			return err
		}
		id, _ := r.LastInsertId()
		t.ID = int(id)
		return nil
	}
	return execOne(ctx, s.CurrentDB(), "UPDATE tags SET name=?,color=? WHERE id=?", t.Name, t.Color, t.ID)
}

// TagDelete 删除标签。taggings 有外键级联，这里只需保证记录本身被清掉。
func (s *Store) TagDelete(ctx context.Context, id int) error {
	if _, err := s.CurrentDB().ExecContext(ctx, "DELETE FROM taggings WHERE tag_id=?", id); err != nil {
		return err
	}
	return execOne(ctx, s.CurrentDB(), "DELETE FROM tags WHERE id=?", id)
}

type EventType struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	Icon      string `json:"icon"`
	IsDefault bool   `json:"is_default"`
	SortOrder int    `json:"sort_order"`
	// IsMeeting：这类往来算不算一次「见面」。电话微信、纯送礼可以关掉，
	// 见面间隔与见面统计只看算见面的类型（无类型的往来一律算见面）。
	IsMeeting bool `json:"is_meeting"`
}

func (s *Store) EventTypeList(ctx context.Context) ([]*EventType, error) {
	rows, err := s.CurrentDB().QueryContext(ctx, "SELECT id,name,color,icon,is_default,sort_order,is_meeting FROM event_types ORDER BY sort_order,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*EventType{}
	for rows.Next() {
		e := &EventType{}
		if err := rows.Scan(&e.ID, &e.Name, &e.Color, &e.Icon, &e.IsDefault, &e.SortOrder, &e.IsMeeting); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

func (s *Store) EventTypeUpsert(ctx context.Context, e *EventType) error {
	if e.ID == 0 {
		r, err := s.CurrentDB().ExecContext(ctx, "INSERT INTO event_types(name,color,icon,is_default,sort_order,is_meeting) VALUES(?,?,?,?,?,?)",
			e.Name, e.Color, e.Icon, e.IsDefault, e.SortOrder, e.IsMeeting)
		if err != nil {
			return err
		}
		id, _ := r.LastInsertId()
		e.ID = int(id)
		return nil
	}
	return execOne(ctx, s.CurrentDB(), "UPDATE event_types SET name=?,color=?,icon=?,is_default=?,sort_order=?,is_meeting=? WHERE id=?",
		e.Name, e.Color, e.Icon, e.IsDefault, e.SortOrder, e.IsMeeting, e.ID)
}

// EventTypeDelete 删除事件类型，并把引用它的往来置为「未分类」。
func (s *Store) EventTypeDelete(ctx context.Context, id int) error {
	if _, err := s.CurrentDB().ExecContext(ctx, "UPDATE events SET type_id=NULL WHERE type_id=?", id); err != nil {
		return err
	}
	return execOne(ctx, s.CurrentDB(), "DELETE FROM event_types WHERE id=?", id)
}

// ===== Tagging =====

// ErrRefMissing 关联的记录不存在。用于「先查后写」的路径：
// INSERT OR IGNORE 会把「外键不存在」和「重复关联」一起吞掉，前端于是收到
// 成功提示、数据却没变——比报错更难发现。
var ErrRefMissing = errors.New("关联的记录不存在，可能已被删除")

func (s *Store) TagAdd(ctx context.Context, targetType, targetID string, tagID int) error {
	// 重复关联仍然走 IGNORE（幂等，双击不报错）；标签不存在则明确报错
	var n int
	if err := s.CurrentDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM tags WHERE id=?", tagID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrRefMissing
	}
	_, err := s.CurrentDB().ExecContext(ctx, "INSERT OR IGNORE INTO taggings(tag_id,target_type,target_id) VALUES(?,?,?)", tagID, targetType, targetID)
	return err
}

func (s *Store) TagRemove(ctx context.Context, targetType, targetID string, tagID int) error {
	_, err := s.CurrentDB().ExecContext(ctx, "DELETE FROM taggings WHERE tag_id=? AND target_type=? AND target_id=?", tagID, targetType, targetID)
	return err
}

func (s *Store) TagsOf(ctx context.Context, targetType, targetID string) ([]*Tag, error) {
	rows, err := s.CurrentDB().QueryContext(ctx,
		`SELECT t.id,t.name,t.color FROM tags t JOIN taggings g ON g.tag_id=t.id WHERE g.target_type=? AND g.target_id=? ORDER BY t.name`,
		targetType, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*Tag{}
	for rows.Next() {
		t := &Tag{}
		if err := rows.Scan(&t.ID, &t.Name, &t.Color); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// ===== Intimacy helpers =====

func calcIntimacyScore(grade, eventCount, memoCount, txCount, daysSinceLast int) int {
	base := grade * 8
	activity := eventCount*10 + memoCount*4 + txCount*3
	decay := math.Exp(-float64(daysSinceLast) / 60.0)
	score := float64(base) + float64(activity)*decay
	if score > 100 {
		score = 100
	}
	if score < 0 {
		score = 0
	}
	return int(score)
}
