package store

import "time"

func parseLocalDay(s string) (time.Time, bool) {
	if len(s) < 10 {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(dateFormat, s[:10], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// daytrunc 抹掉时分秒，天数差不能带着当天几点的影响。
func daytrunc(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}
