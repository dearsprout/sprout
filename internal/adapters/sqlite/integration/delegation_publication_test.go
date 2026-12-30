package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDelegationPublicationPersistsAndReplaysOnlyChosenReply(t *testing.T) {
	for _, tc := range []struct {
		name, request, initial, decision, answer string
		browser                                  bool
	}{
		{"files only", "只发我文件。", "我来整理。", `{"action":"send","text":""}`, "", false},
		{"waiting", "等核对完成请通知我。", "我会核对出处。", `{"action":"send","text":"来源已核对。"}`, "来源已核对。", false},
		{"silent", "背景核对无需单独回复。", "原先的问题已回答。", `{"action":"silent"}`, "", false},
		{"browser approval", "这次浏览需要我批准吗？", "我查一下操作记录。", `{"action":"send","text":"未触发审批。"}`, "本次浏览有 1 项操作经人工批准。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat,
				Mode: chatdata.SessionFork, SourceSessionID: primary.ID, Title: "委派回报验收"})
			sqltest.Require(t, err)
			parent := submitDelegationFixture(t, s, ctx, workdata.Submission{
				SessionID: fork.ID, Text: tc.request, Model: "fixture",
			})
			parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
			const privateReport = "PRIVATE-DELEGATION-WORKER-REPORT"
			input := workdata.Submission{
				ID: recorderr.NewID(), SessionID: fork.ID, ParentID: parent.ID, Kind: "subagent",
				Model: "fixture", Text: "PRIVATE-DELEGATION-WORKER-REQUEST",
			}
			result := privateReport
			if tc.browser {
				input.DelegationRole = workdata.DelegationBrowser
				result = `{"status":"completed","summary":"` + privateReport + `","approvalFacts":[{"approvalId":"PRIVATE-APPROVAL","decision":"allow_once","decidedAt":"2026-01-01T00:00:00Z","action":"browser.manage_windows#navigation"}]}`
			}
			child, err := sqltest.SubmitDelegation(s, ctx, parent, input)
			sqltest.Require(t, err)
			child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			sqltest.Require(t, s.Finish(ctx, parent, tc.initial, ""))
			if tc.name == "files only" {
				_, err := s.WriteArtifact(ctx, child, artifactsdata.ArtifactWrite{Key: "file", Signature: common.SHA256Hex([]byte("file")), Path: "notes.txt", Content: []byte("notes"), MediaType: "text/plain"})
				sqltest.Require(t, err)
			}
			sqltest.Require(t, s.Finish(ctx, child, result, ""))
			continuation := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)

			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var input struct {
					Stream   bool
					Tools    []json.RawMessage
					Messages []struct{ Content string }
				}
				if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || !input.Stream ||
					len(input.Tools) != 0 || len(input.Messages) < 2 ||
					!strings.Contains(input.Messages[len(input.Messages)-1].Content, privateReport) {
					http.Error(w, "unexpected delegation fixture request", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				delta, _ := json.Marshal(tc.decision)
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", delta)
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(provider.Close)

			runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: provider.URL, Model: "fixture"}, nil, nil, nil, nil)
			runCtx, cancel := context.WithCancel(ctx)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				_ = runtime.Run(runCtx)
			}()
			t.Cleanup(func() { cancel(); <-finished })
			deadline := time.Now().Add(8 * time.Second)
			for {
				work, err := s.WorkByID(ctx, fork.ID, continuation.ID)
				sqltest.Require(t, err)
				if work.State == "completed" {
					if work.Result != tc.answer || calls.Load() != 1 {
						t.Fatalf("unexpected settled continuation: result %q, model calls %d", work.Result, calls.Load())
					}
					break
				}
				if work.State != "queued" && work.State != "running" || time.Now().After(deadline) {
					t.Fatalf("continuation did not complete: %s %s", work.State, work.Error)
				}
				time.Sleep(20 * time.Millisecond)
			}

			messages, err := s.Messages(ctx, fork.ID, 100)
			sqltest.Require(t, err)
			want := []string{tc.request, tc.initial}
			if tc.name == "files only" {
				if len(messages) != 3 || len(messages[2].Attachments) != 1 || messages[2].Attachments[0].Name != "notes.txt" {
					t.Fatalf("card-only publication: %+v", messages)
				}
				want = append(want, "")
			}
			if tc.answer != "" {
				want = append(want, tc.answer)
			}
			got := make([]string, 0, len(messages))
			for _, msg := range messages {
				got = append(got, msg.Text)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("fork messages = %q, want %q", got, want)
			}
			mainMessages, err := s.Messages(ctx, primary.ID, 100)
			sqltest.Require(t, err)
			if len(mainMessages) != 0 {
				t.Fatalf("the dedicated primary chat acquired a fork message: %v", mainMessages)
			}
			events, err := s.Events(ctx, fork.ID, 0, 100)
			sqltest.Require(t, err)
			for _, event := range events {
				if event.WorkID == continuation.ID && !strings.Contains(event.Type, ".") {
					t.Fatalf("private model stream entered the public event log: %+v", event)
				}
			}
			assertDelegationPublicPrivacy(t, s, ctx, fork.ID, tc.answer,
				"PRIVATE-DELEGATION-WORKER", "PRIVATE-APPROVAL", "未触发审批", `\"action\"`, `"action":`)
		})
	}
}
