package api

import (
	"net/http"
	"testing"
)

// sort=frequent 是选人控件的排序契约：候选按「算见面」的往来次数从多到少排，
// 没往来的人沉底。选人第一屏永远是最常来往的人，而不是更新时间凑巧晚的。
func TestAPIPeopleSortFrequent(t *testing.T) {
	s := newTestServer(t)
	apiCreatePersonMap(t, s, map[string]any{"name": "冷门"}) // 0 次，应排最后
	often := apiCreatePersonMap(t, s, map[string]any{"name": "常常见"})
	once := apiCreatePersonMap(t, s, map[string]any{"name": "见过一面"})

	// 常常见 3 次；见过一面 1 次。创建顺序故意让「冷门」的 updated_at 最新，
	// 默认排序（updated_at DESC）会把冷门排最前——frequent 必须反过来。
	for i := 0; i < 3; i++ {
		rec := s.do(http.MethodPost, "/api/v1/events/", map[string]any{
			"title": "与常常见吃饭" + string(rune('一'+i)), "event_date": "2026-11-01",
			"participant_ids": []any{often["id"]},
		})
		apiWantStatus(t, http.MethodPost, "/api/v1/events/", rec, http.StatusOK)
	}
	rec := s.do(http.MethodPost, "/api/v1/events/", map[string]any{
		"title": "与见过一面喝茶", "event_date": "2026-11-02",
		"participant_ids": []any{once["id"]},
	})
	apiWantStatus(t, http.MethodPost, "/api/v1/events/", rec, http.StatusOK)

	names := apiNames(t, apiArray(s, "/api/v1/people?limit=20&sort=frequent"))
	if !names["常常见"] || !names["见过一面"] || !names["冷门"] {
		t.Fatalf("sort=frequent 没返回全部三人：%v", names)
	}

	list := apiArray(s, "/api/v1/people?limit=20&sort=frequent")
	if got := evAPIStr(list[0].(map[string]any), "name"); got != "常常见" {
		t.Fatalf("frequent 第一位 = %q，期望 常常见", got)
	}
	if got := evAPIStr(list[1].(map[string]any), "name"); got != "见过一面" {
		t.Fatalf("frequent 第二位 = %q，期望 见过一面", got)
	}
	if got := evAPIStr(list[2].(map[string]any), "name"); got != "冷门" {
		t.Fatalf("frequent 第三位 = %q，期望 冷门（没往来的人沉底）", got)
	}

	// 不带 sort 参数时维持列表页原有口径：updated_at DESC，冷门最新在最前
	defList := apiArray(s, "/api/v1/people?limit=20")
	if got := evAPIStr(defList[0].(map[string]any), "name"); got != "冷门" {
		t.Fatalf("默认排序第一位 = %q，期望 冷门（updated_at 最新）", got)
	}
}
