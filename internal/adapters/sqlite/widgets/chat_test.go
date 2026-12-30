package widgets_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Exercise the real front-door tool pipeline: the encoded envelope is larger
// than a MiB, but the UTF-8 fragment itself is exactly at the limit.
func TestWidgetFullChatTurn(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "小部件"})
	sqltest.Require(t, err)
	const markup = "<p>图</p>"
	fragment := markup + strings.Repeat(" ", data.MaxHTML-len(markup))
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []struct {
				Function struct{ Name, Description string }
			}
		}
		if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) == 0 {
			t.Error("model request", err)
			w.WriteHeader(400)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "user" {
			var description string
			for _, spec := range req.Tools {
				if spec.Function.Name == data.CreateHTML {
					description = spec.Function.Description
				}
			}
			if !strings.Contains(description, "--sprout-widget-on-accent") || !strings.Contains(description, "sprout-widget-state") || !strings.Contains(description, "fallback_text") {
				t.Error("first model request missing widget authoring instructions")
			}
			args, _ := json.Marshal(map[string]string{"html": fragment, "fallback_text": "空间占用"})
			sqltest.WriteToolCall(w, "draw", data.CreateHTML, string(args))
			return
		}
		var result struct {
			Token string `json:"embed_token"`
		}
		if last.Role != "tool" || json.Unmarshal([]byte(last.Content), &result) != nil || len(data.IDs(result.Token)) != 1 {
			t.Errorf("missing tool receipt: %.140s", last.Content)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, "前"+result.Token+"后")
	}))
	defer model.Close()
	run := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "可视化", Model: "fixture"})
	sqltest.Require(t, err)
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); _ = run.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		saved, err := s.WorkByID(ctx, session.ID, w.ID)
		sqltest.Require(t, err)
		if saved.State == "completed" {
			break
		}
		if saved.State == "failed" || saved.State == "cancelled" {
			t.Fatalf("work ended %s: %.150s", saved.State, saved.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 2 || len(messages[1].Cards) != 1 {
		t.Fatal("missing widget reference")
	}
	ref := messages[1].Cards[0]
	if messages[1].Text != "前"+data.Token(ref.ID)+"后" || ref.Summary != "空间占用" {
		t.Fatal("bad placement", ref)
	}
	got, err := s.Widget(ctx, session.ID, ref.ID)
	sqltest.Require(t, err)
	if got.HTML != fragment {
		t.Fatal("lost markup", len(got.HTML))
	}
}
