package api

import (
	"testing"

	icons "github.com/dearsprout/sprout/internal/features/icons"
)

func TestMatchIcon(t *testing.T) {
	for _, tc := range []struct {
		title, text, page string
		want              string
	}{
		{"我的旅行计划", "", "", "airplane"},
		{"跑步记录", "", "", "running_shoe"},
		{"阅读追踪", "", "", "open_book"},
		{"我的记录", "", "<h1>咖啡</h1>", "hot_beverage"},
		{"周末", "", "<style>.coffee{}</style><script>let x='摄影'</script><h1>天气预报</h1>", "sun_behind_cloud"},
		{"X-17", "这个月的记账", "", "ledger"},
		{"AI 新闻", "", "", "robot"},
		{"happy", "", "", "file_folder"},
		{"无题", "", "", "file_folder"},
	} {
		for range 3 {
			if got := MatchIcon(tc.title, tc.text, tc.page); got != tc.want || !icons.Valid(got) {
				t.Fatalf("%q: got %q want %q", tc.title, got, tc.want)
			}
		}
	}
}
