package external_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type openFunc func(context.Context, ext.ThreadSpec) (ext.Thread, error)

func (f openFunc) Open(ctx context.Context, s ext.ThreadSpec) (ext.Thread, error) {
	return f(ctx, s)
}

func TestOpenRetryBeforeInput(t *testing.T) {
	s, a, d, in := setup(t)
	var logs bytes.Buffer
	d.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	in.Lease.JobID, in.RunID = "work-one", "work-one/private-run"
	a.Budget.MaxAttempts = 1
	var opens, writes int
	register(t, a, "write", false, func(context.Context, tool.Action) (tool.Result, error) {
		writes++
		return tool.Result{Text: "done"}, nil
	})
	var token string
	d.Driver = openFunc(func(ctx context.Context, spec ext.ThreadSpec) (ext.Thread, error) {
		opens++
		if opens == 1 {
			token = spec.Tools.Token
			spec.Opening("account/read")
			return s, fmt.Errorf("Bearer %s private-account: %w", token, ext.Interrupted)
		}
		if s.closes != 1 || len(s.inputs) != 0 || spec.Tools.Token != token || token == "" {
			t.Fatal("retried without closing or changed the tool binding")
		}
		return s.Open(ctx, spec)
	})
	s.prompt = func(_ context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
		invoke(t, ep, 1, "write")
		reply(ch, "ok")
	}
	got, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
	if err != nil || got.Status != "completed" || opens != 2 || len(s.inputs) != 1 || writes != 1 || s.closes != 2 {
		t.Fatal(err, got.Status, opens, len(s.inputs), writes, s.closes)
	}
	cp, _, _, err := d.Log.Load(t.Context(), in.RunID)
	if err != nil || cp.Attempts != 1 || cp.ToolCalls != 1 || cp.Inference.Retries != 0 {
		t.Fatal(err, cp.Attempts, cp.ToolCalls, cp.Inference.Retries)
	}
	log := logs.String()
	for _, want := range []string{"work_id=work-one", "role=role", "runtime=outside", "stage=account/read", "error_kind=interrupted", "duration_ms=", "attempt=1", "retrying external thread open", "attempt=2"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing log field %q", want)
		}
	}
	for _, private := range []string{token, "Bearer", "private-account", "private-run", "question"} {
		if strings.Contains(log, private) {
			t.Error("private data in open log")
		}
	}
}

func TestOpenRetryPreservesAcknowledgedInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, a, d, in := setup(t)
		d.Server = &local{}
		a.Budget.MaxRetries = 1
		a.Budget.Timeout = 3 * time.Minute
		a.Model.Timeout = 90 * time.Second
		opens := 0
		d.Driver = openFunc(func(ctx context.Context, spec ext.ThreadSpec) (ext.Thread, error) {
			opens++
			if opens > 1 && spec.ThreadID != "thread" {
				t.Fatal("lost the original handle on resume")
			}
			if opens == 2 {
				spec.Opening("thread/resume")
				time.Sleep(30 * time.Second)
				return nil, context.DeadlineExceeded
			}
			return s.Open(ctx, spec)
		})
		s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
			if n == 0 {
				return // The first submission was acknowledged before the stream broke.
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != a.Model.Timeout {
				t.Errorf("resume reduced turn timeout to %v", time.Until(deadline))
			}
			reply(ch, "ok")
		}
		_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
		if err != nil || opens != 3 || len(s.inputs) != 2 || len(s.inputs[0].Messages) != 1 || len(s.inputs[1].Messages) != 0 {
			t.Fatal(err, opens, len(s.inputs))
		}
	})
}

func TestOpenFailurePolicy(t *testing.T) {
	limit := &ext.Limit{ResetsAt: time.Unix(2000000000, 0)}
	for _, tc := range []struct {
		name        string
		first, want error
		opens       int
	}{
		{"interrupted", ext.Interrupted, ext.Interrupted, 2},
		{"rpc timeout", fmt.Errorf("private: %w", context.DeadlineExceeded), ext.Other, 2},
		{"not installed", ext.NotInstalled, ext.NotInstalled, 1},
		{"login", ext.NotLoggedIn, ext.NotLoggedIn, 1},
		{"quota", limit, limit, 1},
		{"unsupported", ext.ImageUnsupported, ext.ImageUnsupported, 1},
		{"missing", ext.ErrThreadMissing, ext.ErrThreadMissing, 1},
		{"context limit", ext.ContextLimit, ext.ContextLimit, 1},
		{"cancelled", context.Canceled, context.Canceled, 1},
		{"other", ext.Other, ext.Other, 1},
		{"unknown", ext.Failure("private"), ext.Failure("private"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, a, d, in := setup(t)
				a.Budget.MaxRetries = 5
				var logs bytes.Buffer
				d.Logger = slog.New(slog.NewTextHandler(&logs, nil))
				d.Server = &local{}
				opens := 0
				d.Driver = openFunc(func(_ context.Context, spec ext.ThreadSpec) (ext.Thread, error) {
					opens++
					if opens == 1 {
						spec.Opening("initialize")
						return nil, tc.first
					}
					spec.Opening("thread/start")
					return nil, tc.want
				})
				start := time.Now()
				_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
				if !errors.Is(err, tc.want) || opens != tc.opens || len(s.inputs) > 0 || time.Since(start) != time.Duration(opens-1)*250*time.Millisecond {
					t.Fatal(err, opens, len(s.inputs), time.Since(start))
				}
				if (tc.first == limit) != (retry.TerminalReason(err) == retry.QuotaExhausted) {
					t.Fatal("lost terminal classification")
				}
				log := logs.String()
				if strings.Contains(log, "private") || strings.Count(log, "open failed") != opens || strings.Count(log, "retrying") != opens-1 ||
					opens == 2 && (!strings.Contains(log, "stage=thread/start") || !strings.Contains(log, "attempt=2")) {
					t.Error("incorrect or unsafe failure log")
				}
			})
		})
	}
}

func TestOpenCancellation(t *testing.T) {
	for _, when := range []string{"during open", "during backoff"} {
		for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
			t.Run(when+"/"+cause.Error(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					_, a, d, in := setup(t)
					d.Server = &local{}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if cause == context.Canceled {
						time.AfterFunc(100*time.Millisecond, cancel)
					} else {
						a.Budget.Timeout = 100 * time.Millisecond
					}
					opens := 0
					d.Driver = openFunc(func(ctx context.Context, spec ext.ThreadSpec) (ext.Thread, error) {
						opens++
						if when == "during open" {
							<-ctx.Done()
						}
						return nil, ext.Interrupted
					})
					start := time.Now()
					_, err := ext.NewRunner(d).Run(ctx, a, in, nil)
					if !errors.Is(err, cause) || opens != 1 || time.Since(start) != 100*time.Millisecond {
						t.Fatal(err, opens, time.Since(start))
					}
				})
			})
		}
	}
}
