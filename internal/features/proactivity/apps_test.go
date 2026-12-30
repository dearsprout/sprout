package proactivity

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestAppCitationsAndBounds(t *testing.T) {
	at := time.Unix(100, 0)
	p := data.Packet{ObservedAt: at, Apps: []data.App{{ID: "s", Title: "连载", Description: "科幻", Content: "第三集"}}, Messages: []data.Message{{ID: "m", Role: "user", Text: "继续"}}}
	for _, tc := range []struct {
		kind, id, quote string
		message, valid  bool
	}{
		{"offer", "s", "第三集", false, true}, {"offer", "s", "科幻", false, true}, {"offer", "s", "第四集", false, false}, {"offer", "absent", "连载", false, false},
		{"follow_up", "s", "连载", false, false}, {"follow_up", "s", "连载", true, true}, {"offer", "s", "假证据", true, false}, {"heads_up", "s", "第三集", false, false},
	} {
		o := data.Opportunity{Key: "k", Kind: tc.kind, Text: "继续吗", Reason: "已完成", ExpiresAt: at.Add(time.Hour), EvidenceApps: []data.AppCitation{{AppID: tc.id, Quote: tc.quote}}}
		if tc.message {
			o.Evidence = []data.Citation{{MessageID: "m", Quote: "继续"}}
		}
		if err := p.Validate(data.Proposal{Opportunities: []data.Opportunity{o}}); (err == nil) != tc.valid {
			t.Fatalf("%+v %v", tc, err)
		}
	}
	content := AppContent([]byte(`{"episodes":["第一集","二","三","四","五","第六集"],"more":"` + strings.Repeat("文", 4000) + `"}`))
	if len(content) > 2048 || !utf8.ValidString(content) || !strings.Contains(content, "第六集") || !strings.Contains(content, "第一集") || !strings.Contains(content, `"count":6`) {
		t.Fatal("lost series progress")
	}
	if AppContent([]byte("{")) != "" {
		t.Fatal("invalid state")
	}
	var directory data.Packet
	remaining := data.AppBudget
	for range 20 {
		AddApp(&directory, data.App{Title: "连载", Content: strings.Repeat("集", 680)}, &remaining)
	}
	if raw, err := json.Marshal(directory.Apps); err != nil || len(raw)+remaining != data.AppBudget || remaining < 0 || len(directory.Apps) >= data.AppLimit {
		t.Fatal("directory byte budget not enforced")
	}
	var selection data.Selection
	if err := json.Unmarshal([]byte(`{"keys":["k"],"reason":"ok","nextCheckAt":42}`), &selection); err != nil || selection.NextCheckAt != "" || len(selection.Keys) != 1 || RejectionReason(selection, "k") != "ok" {
		t.Fatal("invalid optional time rejected the whole review")
	}
}
