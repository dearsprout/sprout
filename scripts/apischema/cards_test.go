package apischema

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	skin "github.com/dearsprout/sprout/internal/features/skins/contract"
)

func TestCardWireFields(t *testing.T) {
	if len(CardFields) != 15 {
		t.Fatal("incomplete card catalog", CardFields)
	}
	for kind, fields := range CardFields {
		t.Run(kind, func(t *testing.T) {
			c := chat.Card{
				Kind: kind, ID: "id", Title: "title",
				Icon: &chat.AppIcon{URL: "/icon", ETag: "tag"}, IconName: "icon", SessionID: "session", Summary: "summary",
				MediaType: "image/png", Width: 10, Height: 12, URL: "https://example.org", ArtifactID: "artifact",
				IdeaReference:  &chat.IdeaReference{SelectedItemIDs: []string{"item"}},
				AlarmReference: &chat.AlarmReference{ExpectedFireAt: time.Now()},
				Card:           &skin.Card{SkinID: "skin", Name: "name", PreviousSkinID: "old", PreviousName: "old name", PreviousBubbleSource: "source"},
			}
			check := func(all bool) {
				t.Helper()
				data, err := json.Marshal(c)
				if err != nil {
					t.Fatal(err)
				}
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(data, &obj); err != nil {
					t.Fatal(err)
				}
				want := []string{"kind", "id", "title"}
				for _, f := range fields {
					if all || !strings.HasSuffix(f, "?") {
						want = append(want, strings.TrimSuffix(f, "?"))
					}
				}
				slices.Sort(want)
				if !slices.Equal(slices.Sorted(maps.Keys(obj)), want) {
					t.Fatalf("want %v, got %s", want, data)
				}
				for _, v := range obj {
					if string(v) == "null" {
						t.Fatalf("unexpected null in %s", data)
					}
				}
			}
			check(true)
			c.Icon = nil
			c.IconName, c.Summary, c.SelectedItemIDs = "", "", nil
			c.AlarmReference.ExpectedFireAt = time.Time{}
			c.Card.PreviousSkinID, c.Card.PreviousName, c.Card.PreviousBubbleSource = "", "", ""
			if kind == "browser_run" {
				c.URL = ""
			}
			check(false)
		})
	}
}
