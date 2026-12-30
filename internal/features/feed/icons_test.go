package feed

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
)

func TestFeedIconSelection(t *testing.T) {
	for _, tc := range []struct{ input, topic, want string }{
		{`{"title":"阅读","icon":"sun"}`, "", "sun"},
		{`{"title":"阅读","icon":" sun "}`, "", "open_book"},
		{`{"title":"阅读","icon":"SUN"}`, "", "open_book"},
		{`{"title":"阅读","icon":"sun.png"}`, "", "open_book"},
		{`{"title":"阅读","icon":"../sun"}`, "", "open_book"},
		{`{"title":"阅读","category":"咖啡","body":"航天"}`, "", "open_book"},
		{`{"category":"咖啡","icon":42}`, "", "hot_beverage"},
		{`{"kicker":"咖啡","icon":null}`, "", "hot_beverage"},
		{`{"title":"X-17","body":"阅读","icon":[]}`, "航天", "rocket"},
		{`{"body":"咖啡","icon":{}}`, "", "hot_beverage"},
		{`{"title":"X-17","body":"Y-21"}`, "", "newspaper"},
		{`{"body":"` + strings.Repeat("甲", 160) + `咖啡"}`, "", "newspaper"},
	} {
		var draft feeddata.Draft
		if err := json.Unmarshal([]byte(tc.input), &draft); err != nil {
			t.Fatal(err)
		}
		if got := ResolveIcon(tc.topic, draft); got != tc.want || !icons.Valid(got) {
			t.Fatalf("%s: got %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestFeedIconCandidates(t *testing.T) {
	topics := append([]string{"咖啡", "咖啡"}, icons.Names()...)
	names := IconCandidates(topics...)
	if len(names) != 20 || !slices.Contains(names, "hot_beverage") {
		t.Fatal(names)
	}
	for i, name := range names {
		if !icons.Valid(name) || slices.Contains(names[:i], name) {
			t.Fatal(name)
		}
	}
}
