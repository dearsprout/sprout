package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	feed "github.com/dearsprout/sprout/internal/features/feed/contract"
	goals "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideas "github.com/dearsprout/sprout/internal/features/ideas/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	server "github.com/dearsprout/sprout/internal/transport/http"
	"github.com/dearsprout/sprout/scripts/apischema"
)

func TestClientTypesCurrent(t *testing.T) {
	if err := generate("../..", true); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stale"), []byte("outdated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := compareFile(filepath.Join(dir, "stale"), "current"); err == nil {
		t.Fatal("stale output accepted")
	}
}

func TestSerializedContract(t *testing.T) {
	src, err := apischema.Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	s := wireSchema(src)
	ops := discover(src)
	ts, swift, err := s.render(ops)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != len(src.Routes) {
		t.Fatalf("%d operations, %d paths", len(ops), len(src.Routes))
	}
	for record, fields := range s.records {
		for _, f := range fields {
			if strings.Contains(f.key, "_") {
				t.Errorf("%s.%s must use camelCase", record, f.key)
			}
			if strings.HasPrefix(f.typ.ts, "Array<") && strings.HasSuffix(f.typ.ts, "> | null") && !(record == "ModelRuntimeModel" && f.key == "thinking") {
				t.Errorf("%s.%s must return [] for an empty list", record, f.key)
			}
		}
	}
	for _, op := range ops {
		if !strings.Contains(ts, `"`+op.path+`": {`) || !strings.Contains(swift, "// "+op.path+"\n") {
			t.Error(op.path)
		}
		if strings.HasSuffix(op.path, "/events") && strings.HasPrefix(op.path, "GET ") && len(op.event) == 0 {
			t.Errorf("%s missing event", op.path)
		}
	}
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)
	for _, example := range []struct {
		name  string
		value any
	}{
		{"Session", chat.Session{ID: "s", CreatedAt: stamp, Kind: "future_kind"}},
		{"Message", chat.Message{ID: "m", CreatedAt: stamp, TurnState: "private", Cards: []chat.Card{{ID: "r", Kind: "connector_connect"}}}},
		{"Card", chat.Card{ID: "r", Kind: "connector_connect"}},
		{"Card", chat.Card{Kind: "avatar_share", ArtifactID: "a"}},
		{"ChatEvent", chat.Event{Seq: 1, Type: "future_event"}},
		{"ActivityUpdate", server.ActivityUpdate{Kind: "activity.updated", SessionID: "s", ActivityDelta: &server.ActivityDelta{ActionsUpdate: []server.ActivityAction{}, ActionsRemoved: []string{}, Sections: []server.ActivitySection{}}}},
		{"ActivityUpdate", server.ActivityUpdate{Kind: "session.deleted", SessionID: "s", Seq: 8}},
		{"Task", server.Task{ID: "t", DeliveryDeadline: &stamp, CreatedByWorkID: "private"}},
		{"Work", work.Work{Background: true, Submission: work.Submission{ID: "w"}}},
		{"ApprovalList", permissions.ApprovalList{Pending: []permissions.Approval{}, Recent: []permissions.Approval{}}},
		{"Approval", permissions.Approval{AllowedDecisions: []string{"future_choice"}}},
		{"Goal", goals.Goal{ID: "g"}},
		{"IdeaSummary", ideas.Summary{ID: "i"}},
		{"FeedPost", feed.Post{ID: "p"}},
		{"FileEntry", server.FileEntry{Path: "a", ModifiedNS: 10, ModifiedMS: 1}},
	} {
		t.Run(example.name, func(t *testing.T) {
			data, err := json.Marshal(example.value)
			if err != nil {
				t.Fatal(err)
			}
			var values map[string]json.RawMessage
			if err = json.Unmarshal(data, &values); err != nil {
				t.Fatal(err)
			}
			for _, f := range s.records[example.name] {
				v, ok := values[f.key]
				if !ok && !f.optional {
					t.Errorf("missing required field %s", f.key)
				}
				if string(v) == "null" && !strings.HasSuffix(f.typ.ts, " | null") && f.typ.ts != "JSONValue" {
					t.Errorf("unexpected null %s", f.key)
				}
				if string(v) == "[]" && !strings.HasPrefix(f.typ.ts, "Array<") {
					t.Errorf("array %s has wrong type", f.key)
				}
				delete(values, f.key)
			}
			for key := range values {
				t.Errorf("unmapped JSON field %s", key)
			}
		})
	}
	for _, part := range []string{`"unitKey"?: string`, `event: WireJobFrame`, `"afterSeq"?: string`, `"inherited": boolean`, `"createdAt": string`, `"nextDueAt": string | null`, `"pending": Array<Approval>`, `"runs": Array<TaskRun>`, `"icon": AppIcon | null`, `"cards"?: Array<Card>`, `"actionsUpdate"?: Array<ActivityAction>`, `"approvalId"?: string`, `"runs": Array<BrowserRecord>`, `"POST /api/v1/fs/read": { path: never; query: never; request: FileReadRequest; response: FileReadResult`} {
		if !strings.Contains(ts, part) {
			t.Errorf("missing %s", part)
		}
	}
	for _, part := range []string{"@RequiredNullable var icon: AppIcon?", "var pending: [Approval]", "var inherited: Bool", "typealias StreamEvent = ActivityUpdate", "typealias ResponseBody = [Message]"} {
		if !strings.Contains(swift, part) {
			t.Errorf("missing %s", part)
		}
	}
}
