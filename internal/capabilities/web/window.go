package web

import (
	"fmt"
	"slices"
	"time"
)

func SensitivityDays(band string) int {
	switch band {
	case "recent_3d":
		return 3
	case "recent_14d":
		return 14
	case "recent_90d":
		return 90
	case "recent_180d":
		return 180
	}
	return 0
}

func (q Query) WindowDays() int { return SensitivityDays(q.TimeSensitivity) }
func (q Query) validWindow() bool {
	return (q.TimeSensitivity == "" || SensitivityDays(q.TimeSensitivity) > 0) && len(q.Verticals) <= 12 && !slices.ContainsFunc(q.Verticals, func(v string) bool { return !name.MatchString(v) })
}

func news(v string) bool           { return v == "news" || v == "sports" || v == "finance" || v == "weather" }
func (q Query) NewsVertical() bool { return slices.ContainsFunc(q.Verticals, news) }
func (q Query) matchesSource(s Source) bool {
	if len(q.Verticals) == 0 {
		return s.matches("")
	}
	return slices.ContainsFunc(q.Verticals, func(v string) bool { return s.matches(v) || news(v) && s.matches("news") })
}

// Keep immutable source IDs across the stable partition. Never substitute
// crawler timestamps for a missing publication date.
func rankWindow(q Query, hits []Result, now time.Time) ([]Result, string, int) {
	days := q.WindowDays()
	now = now.UTC().Truncate(24 * time.Hour)
	outside := func(at time.Time) bool {
		return days > 0 && (at.IsZero() || at.Before(now.AddDate(0, 0, -days)))
	}
	vertical := q.NewsVertical()
	front, back := make([]Result, 0, len(hits)), []Result{}
	dropped := 0
	for _, h := range hits {
		at := date(h.PublishedAt)
		switch {
		case vertical && (at.IsZero() || at.Before(now.AddDate(0, 0, -14))):
			dropped++
		case outside(at):
			back = append(back, h)
		default:
			front = append(front, h)
		}
	}
	results := append(front, back...)
	results = results[:rankDomains(results, q.Limit)]
	note := ""
	if dropped > 0 && len(results) == 0 {
		note = "整页结果均早于14天或未标日期，已全部剔除。可换角度检索。"
	}
	if n := slices.IndexFunc(results, func(h Result) bool { return outside(date(h.PublishedAt)) }); n >= 0 {
		note = fmt.Sprintf("从第%d条起的%d条超出%d天或无日期，仍可打开。", n+1, len(results)-n, days)
		results[n].Boundary = note
	}
	return results, note, dropped
}
