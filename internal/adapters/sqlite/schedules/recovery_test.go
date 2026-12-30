package schedules_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	publicweb "github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestScheduledProviderFailureResumesOnce(t *testing.T) {
	t.Run("local check", func(t *testing.T) { checkScheduledRecovery(t, false) })
	t.Run("public resolution", func(t *testing.T) { checkScheduledRecovery(t, true) })
}

func checkScheduledRecovery(t *testing.T, public bool) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	const source = "https://example.org/notice"
	text := "Check status"
	var reads, setup atomic.Int32
	var options []toolspkg.Option
	if public {
		text += " " + source
		options = append(options, toolspkg.WithPublicReader(func(_ context.Context, url string) (publicweb.Page, error) {
			reads.Add(1)
			if url != source {
				t.Errorf("unexpected URL %q", url)
			}
			return publicweb.Page{URL: source, Status: "success", Complete: true, Paragraphs: []publicweb.Paragraph{{Index: 1, Text: "public evidence"}}}, nil
		}))
	}
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Title: "Daily report", Text: text, Due: time.Now(), Mode: schedulesdata.TaskFollowup, Interval: 86400, PublicResearch: public})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) == 0 {
			t.Error("expected request", err)
			http.Error(w, "fixture", 400)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if public {
			switch setup.Add(1) {
			case 1:
				fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"read","type":"function","function":{"name":"browser.open","arguments":"{\"url_id\":\"https://example.org/notice\"}"}}]}}]}`)
				return
			case 2:
				if last.Role != "tool" || !strings.Contains(last.Content, "public evidence") {
					t.Error("expected complete source")
				}
				fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"public evidence https://example.org/notice"}}]}`)
				return
			}
			if !strings.Contains(last.Content, task.Text) || !strings.Contains(req.Messages[len(req.Messages)-2].Content, "public evidence") {
				t.Error("expected saved evidence and original task")
			}
		} else if last.Content != task.Text {
			t.Error("expected original request")
		}
		if calls.Add(1) <= 3 {
			http.Error(w, "temporary", 500)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"deliver\":true,\"text\":\"Updated\",\"reason\":\"Verified\"}"}}]}`)
	}))
	defer model.Close()
	runUntil := func(want string) string {
		t.Helper()
		run, stop := context.WithTimeout(ctx, 8*time.Second)
		done := make(chan error, 1)
		worker := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil, options...)
		go func() { done <- worker.Run(run) }()
		defer func() { stop(); sqltest.Require(t, <-done) }()
		for {
			var id, phase, reason string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id,phase,coalesce(terminal_reason,'') FROM work_items w JOIN job_runs r ON r.request_id=w.work_id WHERE r.job_id=?`, task.ID).Scan(&id, &phase, &reason))
			if phase == want && reason == "" {
				return id
			}
			if phase == "terminal" || run.Err() != nil {
				t.Fatalf("phase %s failure %s calls %d", phase, reason, calls.Load())
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	id := runUntil("schedule_recovery")
	var delay, attempt int
	var due time.Time
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT next_attempt_at,recovery_backoff_seconds,attempt_count FROM job_runs WHERE request_id=? AND status='queued'`, id).Scan(common.TimeInto(&due), &delay, &attempt))
	if calls.Load() != 3 || !due.After(time.Now()) || delay != 60 || attempt != 1 {
		t.Fatal(calls.Load(), due, delay, attempt)
	}
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer s.Close()
	sqltest.Require(t, s.Migrate(ctx))
	if _, err := s.Claim(ctx, "early", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal("early claim", err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE job_runs SET next_attempt_at=utc_now() WHERE request_id=?`, id)
	sqltest.Require(t, err)
	if next := runUntil("terminal"); next != id {
		t.Fatal("changed work", next)
	}
	for range 2 {
		sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
	}
	runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT attempt_count FROM job_runs WHERE request_id=? AND next_attempt_at IS NULL AND error_text IS NULL`, id).Scan(&attempt))
	if public && reads.Load() != 1 {
		t.Fatal("public reads", reads.Load())
	}
	if calls.Load() != 4 || attempt != 2 || len(runs) != 1 || runs[0].State != "succeeded" || runs[0].DeliveryState != "delivered" || len(messages) != 1 || messages[0].Text != "Updated" {
		t.Fatal(calls.Load(), attempt, runs, messages)
	}
}

func TestScheduledRecoveryGuards(t *testing.T) {
	for _, scenario := range []string{"effect", "unknown", "visible", "in flight", "receipt", "unknown receipt", "unrecognized receipt", "confirmed receipt", "read only", "delivery", "non-provider", "next slot", "deadline", "window", "attempts", "cancel", "expire", "backoff"} {
		t.Run(scenario, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			now := time.Now().UTC()
			input := schedulesdata.Task{SessionID: session.ID, Text: "report", Due: now, Mode: schedulesdata.TaskFollowup}
			if scenario == "next slot" {
				input.Interval = 30
			}
			if scenario == "window" {
				input.Due = now.Add(-time.Hour)
			}
			if scenario == "expire" {
				input.Interval = 120
			}
			task, err := s.CreateTask(ctx, input)
			sqltest.Require(t, err)
			sqltest.Require(t, s.Tick(ctx, now))
			work, err := s.Claim(ctx, "worker", time.Minute)
			sqltest.Require(t, err)
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := s.Pool.ExecContext(ctx, q, args...)
				sqltest.Require(t, err)
			}
			it := agent.Text("user", "report")
			cp := agent.Checkpoint{Version: 1, ItemSeq: 1, StartedAt: now, Inference: agent.InferenceState{Active: true, Recovery: retry.RetryState{Exhausted: retry.RetryProvider}}}
			switch scenario {
			case "effect":
				it.Effect = "external update"
			case "unknown":
				it = agent.ToolResult("c", 1, toolresult.ToolUnknown, "unknown")
			case "visible":
				cp.Inference.Visible = true
			case "in flight":
				cp.InFlight = &agent.InFlightCall{ID: "c"}
			case "non-provider":
				cp.Inference.Recovery.Exhausted = retry.RetryProtocol
			case "deadline":
				exec("UPDATE job_inputs SET delivery_expires_at=? WHERE job_id=?", common.TimeBind(now.Add(time.Second)), task.ID)
			case "attempts":
				exec("UPDATE job_runs SET attempt_count=6 WHERE request_id=?", work.ID)
			case "backoff":
				exec("UPDATE job_runs SET attempt_count=4 WHERE request_id=?", work.ID)
			case "delivery":
				exec(`INSERT INTO deliveries(delivery_id,job_id,source_run_id,payload_json,status,next_attempt_at,created_at,updated_at) SELECT job_run_id,job_id,job_run_id,'{}','pending',utc_now(),utc_now(),utc_now() FROM job_runs WHERE request_id=?`, work.ID)
			}
			it.Seq = 1
			sqltest.Require(t, s.Commit(ctx, job.Lease{JobID: work.ID, Owner: work.Owner, Generation: work.Generation}, work.ID, []agent.Item{it}, cp))
			switch scenario {
			case "receipt":
				exec("INSERT INTO run_call_receipts VALUES(?,1,'c',lower(hex(zeroblob(32))),1,1,NULL)", work.ID)
			case "unknown receipt", "unrecognized receipt", "confirmed receipt", "read only":
				result := map[string]string{
					"unknown receipt": `{"Status":"unknown"}`, "unrecognized receipt": `{}`,
					"confirmed receipt": `{"Status":"completed","Effect":"sent"}`,
					"read only":         `{"Status":"completed"}`,
				}
				exec("INSERT INTO run_call_receipts VALUES(?,1,'c',lower(hex(zeroblob(32))),1,1,?)", work.ID, result[scenario])
			}
			ok, err := s.DeferScheduledInference(ctx, work, "temporary provider failure")
			sqltest.Require(t, err)
			if ok != (scenario == "cancel" || scenario == "expire" || scenario == "backoff" || scenario == "read only") {
				t.Fatal("deferred", ok)
			}
			if !ok {
				return
			}
			if err := s.Finish(ctx, work, "stale", ""); !errors.Is(err, job.ErrLease) {
				t.Fatal("stale lease", err)
			}
			switch scenario {
			case "cancel":
				sqltest.Require(t, s.CancelTask(ctx, session.ID, task.ID))
				if _, err := s.Claim(ctx, "cancelled", time.Minute); !errors.Is(err, job.ErrNoWork) {
					t.Fatal(err)
				}
			case "expire":
				sqltest.Require(t, s.Tick(ctx, now.Add(121*time.Second)))
				runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 5)
				sqltest.Require(t, err)
				if len(runs) != 2 || runs[0].State != "queued" || runs[1].State != "failed" || !strings.Contains(runs[1].ExecutionReason, "provider") {
					t.Fatal(runs)
				}
			case "backoff":
				var delay int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT recovery_backoff_seconds FROM job_runs WHERE request_id=?", work.ID).Scan(&delay))
				if delay != 480 {
					t.Fatal(delay)
				}
			}
		})
	}
}
