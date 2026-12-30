package assistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestRestartExtendsOnlyClaimedWorkBeforeResumingInference(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "work.sqlite")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func() *sqlite.Store {
		s, err := sqlite.Open(ctx, path, policies.New())
		check(err)
		t.Cleanup(s.Close)
		check(s.Migrate(ctx))
		return s
	}
	s := open()
	session, err := s.EnsurePrimarySession(ctx)
	check(err)
	v := map[string]string{"session/title": "old title", "retired/item": "original"}
	src := map[string]string{"session/title": "instance", "retired/item": "builtin"}
	body, err := json.Marshal(struct{ V, S map[string]string }{v, src})
	check(err)
	old, err := json.Marshal(map[string]any{"version": 1, "revision": fmt.Sprintf("%x", sha256.Sum256(body)), "values": v, "sources": src})
	check(err)
	s.SetAdmissionSnapshot(func() json.RawMessage { return old })
	submit := func() workdata.Work {
		w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "test"})
		check(err)
		return w
	}
	submit()
	peer := submit()
	w, err := s.Claim(ctx, "first", time.Minute)
	check(err)
	run := func(ctx context.Context, w workdata.Work, script *llmtest.Script) error {
		a := agent.Agent{ID: "chat", Model: agent.Model{Ref: "fixture"}, Budget: agent.Budget{MaxSteps: 2}}
		in := agent.RunInput{RunID: w.ID, Lease: job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, Input: []agent.Item{agent.Text("user", "test")}}
		_, err := runtimetest.New(script, s).Run(ctx, &a, in, nil)
		return err
	}
	if err := run(ctx, w, &llmtest.Script{Replies: []llmtest.Reply{{Err: context.Canceled}}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at='2000-01-01 00:00:00' WHERE work_id=?`, w.ID)
	check(err)
	s.Close()
	s = open()
	resumed, err := s.Claim(ctx, "second", time.Minute)
	check(err)
	if resumed.ID != w.ID || resumed.Resume == nil || !resumed.Resume.Cursor.Inference.Active {
		t.Fatal("lost in-flight inference")
	}
	candidate, err := json.Marshal(prompt.Defaults())
	check(err)
	if err := s.ExtendWorkPrompts(ctx, w, old, candidate); !errors.Is(err, job.ErrLease) {
		t.Fatal("expired lease could rebind", err)
	}
	foreign := resumed
	foreign.SessionID = "another-session"
	if err := s.ExtendWorkPrompts(ctx, foreign, old, candidate); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("wrong session could rebind", err)
	}
	if err := s.ExtendWorkPrompts(ctx, resumed, candidate, candidate); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("wrong prior binding accepted", err)
	}
	const added = "judgment/exec-ordinary"
	live, _ := consumerPromptCatalog(t, " current", added)
	rt := &Runtime{store: s, prompts: live}
	script := replies(llm.Assistant("finished"))
	rt.handlers = job.NewRouter(func(w workdata.Work) string { return w.Kind }, func(ctx context.Context, w workdata.Work) error {
		if promptdata.Resolve(ctx, "session/title") != "old title" || promptdata.Resolve(ctx, added) != promptdata.Block(added)+" current" {
			t.Fatal("wrong prompt selection")
		}
		if err := run(ctx, w, script); err != nil {
			return err
		}
		return s.Finish(ctx, w, "finished", "")
	})
	check(rt.execute(ctx, resumed))
	if len(script.Requests) != 1 {
		t.Fatal("wrong attempt count")
	}
	s.Close()
	s = open()
	saved, err := s.WorkPrompts(ctx, session.ID, w.ID)
	check(err)
	other, err := s.WorkPrompts(ctx, session.ID, peer.ID)
	check(err)
	complete, err := s.WorkByID(ctx, session.ID, w.ID)
	check(err)
	if !bytes.Equal(other, old) || bytes.Equal(saved, old) || complete.State != "completed" {
		t.Fatal("shared revision changed or work failed")
	}
	snap, changed, err := prompt.Recover(saved, nil)
	check(err)
	if changed || promptdata.Resolve(prompt.WithSnapshot(ctx, snap), added) != promptdata.Block(added)+" current" {
		t.Fatal("updated revision was not pinned")
	}
}
