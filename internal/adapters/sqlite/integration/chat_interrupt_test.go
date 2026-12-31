package integration_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestChatInterruptDuringInference(t *testing.T) {
	s, parent := sqltest.Database(t)
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	turn, err := s.Submit(ctx, workdata.Submission{Kind: "chat", SessionID: session.ID, Text: "initial request", Model: "fixture"})
	sqltest.Require(t, err)
	var calls atomic.Int32
	interrupted := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		if calls.Add(1) == 1 {
			_, err := s.SubmitWorkInput(ctx, session.ID, turn.ID, "supplement", "followup-unique")
			if err != nil {
				t.Error(err)
				return
			}
			select {
			case <-r.Context().Done():
				close(interrupted)
			case <-ctx.Done():
			}
			return
		}
		if !strings.Contains(string(body), "followup-unique") {
			t.Error("followup missing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"updated\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: provider.URL, Model: "fixture"}, nil, nil, nil, nil)
	done := make(chan struct{})
	go func() { defer close(done); _ = runtime.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for ctx.Err() == nil {
		got, err := s.WorkByID(ctx, session.ID, turn.ID)
		if err == nil && got.State == "completed" {
			select {
			case <-interrupted:
			case <-ctx.Done():
				t.Fatal("provider was not interrupted")
			}
			if calls.Load() != 2 || got.Result != "updated" {
				t.Fatal(calls.Load(), got.Result)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("turn did not finish", calls.Load())
}
