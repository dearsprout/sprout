package ideas

import (
	"encoding/json"
	"slices"
	"testing"

	icons "github.com/dearsprout/sprout/internal/features/icons"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

func TestResolveIdeaIcon(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"title":"阅读追踪","icon":"sun"}`, "sun"},
		{`{"title":"阅读追踪","icon":"sun.png"}`, "open_book"},
		{`{"title":"阅读追踪","icon":" SUN "}`, "open_book"},
		{`{"title":"阅读追踪","icon":42}`, "open_book"},
		{`{"summary":"咖啡","icon":null}`, "hot_beverage"},
		{`{"title":"X-17","summary":"Y-21"}`, "light_bulb"},
	} {
		var detail ideasdata.Detail
		if err := json.Unmarshal([]byte(tc.input), &detail); err != nil {
			t.Fatal(err)
		}
		if got := ResolveIcon(detail.Summary); got != tc.want || !icons.Valid(got) {
			t.Fatalf("%s: %s, want %s", tc.input, got, tc.want)
		}
	}
	p := preparedFixture()
	before := ProposalDigest(p)
	p.Detail.Icon = "bell"
	if ProposalDigest(p) != before {
		t.Fatal("display hint changed reviewed content")
	}
	names := IconCandidates([]string{"咖啡", "咖啡", "阅读追踪"})
	if !slices.Contains(names, "hot_beverage") || len(names) > 20 {
		t.Fatal(names)
	}
	for i, name := range names {
		if !icons.Valid(name) || slices.Contains(names[:i], name) {
			t.Fatal(name)
		}
	}
}
