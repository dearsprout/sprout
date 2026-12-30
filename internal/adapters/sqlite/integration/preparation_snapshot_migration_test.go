package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/assistant"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func r10IndependentIdea(kind string) ideasdata.Proposal {
	p := ideasdata.Proposal{Key: "independent-" + kind, EvidenceMessageIDs: []string{"independent-source"}, Detail: ideasdata.Detail{
		Summary: ideasdata.Summary{Category: "生活规划", Title: "本地记录", Summary: "已准备完成的个人记录应用", Kind: chatdata.SessionApp},
		Preview: ideasdata.Preview{Title: "准备好的记录工具", Description: "确认后建立独立应用并保存记录"},
		Items:   []ideasdata.Item{{ID: "main", Title: "记录", Summary: "保存个人记录", Selectable: true}},
	}}
	if kind == "markdown" {
		p.Sections = map[string]string{"main": "# 本地记录\n\n独立验收的完整文档。"}
		return p
	}
	p.Build = &ideasdata.BuildSpec{Version: 1, Kind: kind}
	switch kind {
	case ideas.StaticBuild:
		p.Detail.Items = append(p.Detail.Items, ideasdata.Item{ID: "extra", Title: "备选", Summary: "可以不选", Selectable: true})
		p.Build.Materials = map[string]string{"main": "独立验收选中卡", "extra": "独立验收排除卡"}
	case ideas.DynamicBuild:
		p.Build.Materials = map[string]string{"main": "每次添加记录时，保存并展示累计次数。"}
	}
	return p
}

func r10IndependentFeedCheckpoint(t *testing.T, s *sqlite.Store, sessionID string, legacy bool) workdata.Work {
	t.Helper()
	run, err := s.SubmitFeedRun(t.Context(), feeddata.RunRequest{SessionID: sessionID, Instruction: "A useful public explanation", Model: "fixture"})
	sqltest.Require(t, err)
	w := sqltest.LeaseFeed(t, s, run)
	plan, err := s.FeedEditorialPlan(t.Context(), w)
	sqltest.Require(t, err)
	if plan.ReaderContext == nil {
		t.Fatal("missing reader context")
	}
	ids := []string{}
	for _, item := range plan.ReaderContext.Items {
		ids = append(ids, item.ID)
	}
	drafts := []feeddata.Draft{
		{Title: "A useful prepared explanation", Body: "Prepared material based on the saved reader preference.", Why: "Related to the earlier preference"},
		{Title: "A prepared explanation", Body: "A useful complete explanation.", Why: "Fits the saved brief"},
		{Title: "Useful generic explanation", Body: "A supported explanation", Why: "Matches the brief"},
		{Title: "Your running plan", Body: "A running plan prepared under the old preference.", Why: "You asked for running plans"},
	}
	stories := []any{}
	for _, draft := range drafts {
		stories = append(stories, map[string]any{"draft": draft, "assignment": map[string]any{"relevantContextIds": ids}})
	}
	version := feeddata.DeskVersion
	if legacy {
		version = 2
	}
	editorial, err := json.Marshal(map[string]any{"version": version, "written": true, "stories": stories})
	sqltest.Require(t, err)
	raw, err := json.Marshal(plan)
	sqltest.Require(t, err)
	final, err := json.Marshal(feeddata.Publication{Drafts: drafts[:1]})
	sqltest.Require(t, err)
	cp, err := json.Marshal(sqltest.RunFixture{Version: 1,
		System:   "current scoped editorial fixture",
		Messages: []runagent.Item{runagent.Text("user", string(raw))},
		Final:    string(final),
		Feed:     editorial,
	})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, t.Context(), w, cp))
	return w
}

func TestR10IndependentFeedFinalRechecksSavedMemory(t *testing.T) {
	for _, change := range []string{"unchanged", "memory", "soul", "identity", "unreadable", "primary"} {
		t.Run(change, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			value := proactivitydata.UserContext{Identity: "original identity", Soul: "original soul", Memory: "original memory"}
			broken := false
			s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
				if broken {
					return value, errors.New("unreadable")
				}
				return value, nil
			})
			w := r10IndependentFeedCheckpoint(t, s, primary.ID, false)
			switch change {
			case "memory":
				value.Memory = "changed memory"
			case "soul":
				value.Soul = "changed soul"
			case "identity":
				value.Identity = "changed identity"
			case "unreadable":
				broken = true
			case "primary":
				_, err = s.Pool.ExecContext(ctx, `UPDATE session_settings SET is_primary=false WHERE session_id=?1`, primary.ID)
				sqltest.Require(t, err)
			}
			var cp sqltest.RunFixture
			saved, err := s.WorkByID(ctx, primary.ID, w.ID)
			sqltest.Require(t, err)
			cp, err = sqltest.ReadTrace(saved.Resume)
			sqltest.Require(t, err)
			sqltest.Require(t, s.Finish(ctx, w, cp.Final, ""))
			var posts int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, w.ID).Scan(&posts))
			want := 0
			if change == "unchanged" {
				want = 1
			}
			if posts != want {
				t.Fatalf("saved memory %s: published=%d want=%d", change, posts, want)
			}
		})
	}
}

func TestR10IndependentIdentityFrontmatterChangesSnapshot(t *testing.T) {
	s, ctx := sqltest.Database(t)
	root := os.Getenv("SPROUT_R10_ACCEPTANCE_ROOT")
	if root == "" {
		root = "../../../../build/qa/round-10-independent"
	}
	sqltest.Require(t, os.MkdirAll(filepath.Join(root, "state"), 0700))
	home, err := os.MkdirTemp(filepath.Join(root, "state"), "identity-fixture-")
	sqltest.Require(t, err)
	documents := identity.NewDocuments(home)
	sqltest.Require(t, os.WriteFile(filepath.Join(home, "IDENTITY.md"), []byte("---\nname: Before\ncharacter: cautious\n---\nStable body.\n"), 0600))
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		notes, e := documents.ReadContextDocuments()
		return proactivitydata.UserContext{Identity: notes.Identity, Soul: notes.Soul, Memory: notes.Memory}, e
	})
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	var before, after proactivitydata.Packet
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var e error
		before, e = ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		return e
	}))
	if !strings.Contains(before.UserContext.Identity, "character: cautious") {
		t.Fatal("structured identity missing from private snapshot")
	}
	doc, err := documents.ReadPersonaDocument(persona.IdentityDocument)
	sqltest.Require(t, err)
	_, err = documents.SavePersonaDocument(persona.IdentityDocument, strings.Replace(doc.Markdown, "name: Before", "name: After", 1), doc.Version)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var e error
		after, e = ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		return e
	}))
	if before.Signature == after.Signature || before.UserContext.Version == after.UserContext.Version {
		t.Fatal("frontmatter-only edit did not invalidate private snapshot")
	}
}

// Characterizes the pre-existing conversation snapshot gap separately from R10 memory invalidation.
func TestR10IndependentLegacyFeedContradictedConversation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	proactiveMessage(t, s, primary.ID, "I want a daily running plan.", time.Now().Add(-time.Hour))
	w := r10IndependentFeedCheckpoint(t, s, primary.ID, true)
	proactiveMessage(t, s, primary.ID, "I no longer want running plans. Do not recommend them.", time.Now())
	if err := s.Finish(ctx, w, `{"drafts":[{"title":"Your running plan","body":"A running plan prepared under the old preference.","why":"You asked for running plans"}]}`, ""); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("obsolete feed checkpoint accepted: %v", err)
	}
	var posts int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, w.ID).Scan(&posts))
	if posts != 0 {
		t.Fatalf("R11 candidate: legacy feed published %d post after explicit conversation refusal", posts)
	}
}

func TestR10IndependentTypedPreparationIsAtomic(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	p := r10IndependentIdea(ideas.DynamicBuild)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, []ideasdata.Proposal{p}, time.Now())
	}))
	id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
	before, err := s.IdeaDetail(ctx, id)
	sqltest.Require(t, err)
	for _, column := range []string{"detail", "sections", "build_spec"} {
		if _, err := s.Pool.ExecContext(ctx, "UPDATE ideas SET "+column+"='{\"tampered\":\"changed\"}' WHERE idea_id=?1", id); err == nil {
			t.Fatal("published preview changed", column)
		}
	}
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER independent_late_failure BEFORE INSERT ON idea_executions BEGIN SELECT RAISE(ABORT,'controlled late write failure'); END`)
	sqltest.Require(t, err)
	input := ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: recorderr.NewID()}
	_, failed := s.ExecuteIdea(ctx, id, input)
	_, err = s.Pool.ExecContext(ctx, `DROP TRIGGER independent_late_failure`)
	sqltest.Require(t, err)
	if failed == nil {
		t.Fatal("fixture did not cause late execution failure")
	}
	for _, table := range []string{"apps", "app_publications", "idea_executions", "session_events"} {
		var count int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count))
		if count != 0 {
			t.Fatal("partial result after rollback", table, count)
		}
	}
	first, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	again, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if first.ID != again.ID || first.App.ID != again.App.ID {
		t.Fatal("retry duplicated execution")
	}
	input.ItemIDs = []string{"main"}
	input.Mode = ideasdata.SelectedItems
	if _, err := s.ExecuteIdea(ctx, id, input); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("request ID allowed changed selection: %v", err)
	}
	after, err := s.IdeaDetail(ctx, id)
	sqltest.Require(t, err)
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	if !bytes.Equal(a, b) {
		t.Fatal("activation changed the saved preview")
	}
}

// Use a short role deadline to exercise an in-flight stream timeout and
// durable retry exhaustion without waiting for a production-sized request.
func TestProactivityRoleTimeoutStopsPrivately(t *testing.T) {
	const timeout = time.Second
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{Memory: "I enjoy quiet writing exercises."}, nil
	})
	setObservationMorning(t, s)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	var workID string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, primary.ID).Scan(&workID))
	var calls atomic.Int32
	var timedOut atomic.Bool
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			// A stream that begins successfully but never supplies completion.
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				timedOut.Store(true)
			case <-time.After(10 * timeout):
			}
			return
		}
		http.Error(w, "synthetic unavailable", 503)
	}))
	defer fixture.Close()
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
	runtime.SetAgents(func() assistant.Registry {
		return assistant.Registry{"proactivity": {Agent: runagent.Agent{ID: "proactivity", Model: runagent.Model{Ref: "fixture", Timeout: timeout}}}}
	})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runtime.Run(runCtx) }()
	t.Cleanup(func() { cancel(); <-done })
	start := time.Now()
	deadline := start.Add(15 * time.Second)
	lastFailures := 0
	var workState string
	for time.Now().Before(deadline) {
		var failures int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT w.status,x.failed_attempt_count FROM work_items w JOIN work_executions x USING(work_id) WHERE w.work_id=?1`, workID).Scan(&workState, &failures))
		if workState == "completed" || workState == "failed" {
			break
		}
		if failures > lastFailures {
			lastFailures = failures
			_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, workID)
			sqltest.Require(t, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if workState != "failed" || calls.Load() != 3 || !timedOut.Load() || time.Since(start) < timeout {
		t.Fatalf("unbounded/incorrect timeout recovery: state=%s calls=%d timedOut=%v duration=%v", workState, calls.Load(), timedOut.Load(), time.Since(start))
	}
	messages, err := s.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	visible, err := s.Work(ctx, primary.ID)
	sqltest.Require(t, err)
	var notifications, appsCount, ideasCount int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM deliveries`).Scan(&notifications))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_settings WHERE kind='app'`).Scan(&appsCount))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM ideas`).Scan(&ideasCount))
	if len(messages) != 0 || len(visible) != 0 || notifications != 0 || appsCount != 0 || ideasCount != 0 {
		t.Fatal("failed private preparation escaped into client state")
	}
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
	var checks int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&checks))
	if checks != 2 {
		t.Fatal("unchanged failed packet must retry after backoff", checks)
	}
	t.Logf("private terminal state=%s after %d calls (one role timeout), no messages/outbox/apps/ideas/public work; same signature eligible after backoff", workState, calls.Load())
}

func TestR10IndependentDaemonMigrationHTTPAndRestart(t *testing.T) {
	binary, root := os.Getenv("SPROUT_R10_ACCEPTANCE_BINARY"), os.Getenv("SPROUT_R10_ACCEPTANCE_ROOT")
	if binary == "" || root == "" {
		t.Skip("set isolated frozen candidate and root")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:62810")
	sqltest.Require(t, err)
	listener.Close()
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Independent side chat", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	proactiveMessage(t, s, primary.ID, "Keep this original message", time.Now().Add(-time.Hour))
	baselineInput := ideasdata.ExecuteInput{SessionID: side.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	doc := r10IndependentIdea("markdown")
	doc.Key = "baseline"
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, []ideasdata.Proposal{doc}, time.Now())
	}))
	baseline, err := s.ExecuteIdea(ctx, ideasstore.PersonalizedIdeaID(primary.ID, doc.Key), baselineInput)
	sqltest.Require(t, err)
	baselineArtifacts, err := s.Artifacts(ctx, baseline.App.ID)
	sqltest.Require(t, err)
	if len(baselineArtifacts) != 1 {
		t.Fatal("baseline artifact missing")
	}
	baselineJSON, err := json.Marshal(baselineArtifacts)
	sqltest.Require(t, err)
	// Persist a current reviewed card before restarting the same schema.
	saved := r10IndependentIdea("markdown")
	source := proactiveMessage(t, s, primary.ID, "Prepare the local record document.", time.Now())
	saved.EvidenceMessageIDs = []string{source}
	saved.Detail.ID = ideasstore.PersonalizedIdeaID(primary.ID, saved.Key)
	saved = reviewedLegacyIdea(t, saved)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		packet, err := ideasstore.ProactivePacket(ctx, tx, primary.ID, time.Now())
		if err != nil {
			return err
		}
		return ideasstore.ApplyProactiveIdeasWithConnectors(ctx, tx, primary.ID, []ideasdata.Proposal{saved}, time.Now(), packet)
	}))
	home := filepath.Join(root, "state")
	for _, path := range []string{home, filepath.Join(root, "workspace"), filepath.Join(root, "cache")} {
		sqltest.Require(t, os.MkdirAll(path, 0700))
	}
	sqltest.Require(t, os.Chmod(home, 0700))
	assistantHome := prepareFixtureInstance(t, root)
	sqltest.Require(t, os.WriteFile(filepath.Join(assistantHome, "MEMORY.md"), []byte("I prefer measured technical explanations."), 0600))
	documents := identity.NewDocuments(assistantHome)
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		notes, err := documents.ReadContextDocuments()
		return proactivitydata.UserContext{Identity: notes.Identity, Soul: notes.Soul, Memory: notes.Memory}, err
	})
	w := r10IndependentFeedCheckpoint(t, s, primary.ID, false)
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, os.WriteFile(filepath.Join(assistantHome, "MEMORY.md"), []byte("Do not publish those prepared technical explanations."), 0600))
	privateEnv := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "SPROUT_DATABASE_PATH=" + os.Getenv("SPROUT_TEST_DATABASE_PATH"), "SPROUT_LISTEN=127.0.0.1:62810", "SPROUT_HOME=" + home, "SPROUT_CACHE_DIR=" + filepath.Join(root, "cache"), "SPROUT_WORKSPACE_DIR=" + filepath.Join(root, "workspace")}
	envJSON, _ := json.MarshalIndent(privateEnv, "", "  ")
	sqltest.Require(t, os.WriteFile(filepath.Join(root, "environment.json"), envJSON, 0600))
	client := &http.Client{Timeout: 3 * time.Second}
	base := "http://127.0.0.1:62810"
	request := func(method, path string, input any) (int, []byte) {
		var reader io.Reader
		if input != nil {
			raw, e := json.Marshal(input)
			sqltest.Require(t, e)
			reader = bytes.NewReader(raw)
		}
		req, e := http.NewRequest(method, base+path, reader)
		sqltest.Require(t, e)
		req.Header.Set("Content-Type", "application/json")
		response, e := client.Do(req)
		sqltest.Require(t, e)
		defer response.Body.Close()
		raw, e := io.ReadAll(response.Body)
		sqltest.Require(t, e)
		return response.StatusCode, raw
	}
	var executions []ideasdata.Execution
	var inputs []ideasdata.ExecuteInput

	for run := 0; run < 2; run++ {
		log, e := os.OpenFile(filepath.Join(root, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		sqltest.Require(t, e)
		command := exec.Command(binary, "run")
		command.Env = privateEnv
		command.Stdout = log
		command.Stderr = log
		sqltest.Require(t, command.Start())
		stopped := false
		stop := func() {
			if !stopped {
				command.Process.Kill()
				command.Wait()
				log.Close()
				stopped = true
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(20 * time.Second)
		ready := false
		for time.Now().Before(deadline) {
			response, e := client.Get(base + "/healthz")
			if e == nil {
				response.Body.Close()
				if response.StatusCode == 200 {
					ready = true
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ready {
			t.Fatal("isolated daemon did not become healthy")
		}
		if run == 0 {
			var migrations int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&migrations))
			if migrations != common.SchemaVersion {
				t.Fatal("migration count", migrations)
			}
			var refs []string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT source_refs_json FROM ideas WHERE idea_id=?1`, saved.Detail.ID).Scan(common.JsonInto(&refs)))
			if len(refs) != 1 || refs[0] != source {
				t.Fatal("restart changed current provenance", refs)
			}
			for _, kind := range []string{ideas.StaticBuild, ideas.DynamicBuild} {
				p := r10IndependentIdea(kind)
				sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
					return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, []ideasdata.Proposal{p}, time.Now())
				}))
			}
			for _, kind := range []string{"markdown", ideas.StaticBuild, ideas.DynamicBuild} {
				id := ideasstore.PersonalizedIdeaID(primary.ID, "independent-"+kind)
				status, preview := request("GET", "/api/v1/ideas/"+id, nil)
				if status != 200 {
					t.Fatal("preview HTTP", status, string(preview))
				}
				input := ideasdata.ExecuteInput{SessionID: side.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
				if kind == ideas.StaticBuild {
					input.Mode = ideasdata.SelectedItems
					input.ItemIDs = []string{"main"}
				}
				status, raw := request("POST", "/api/v1/ideas/"+id+"/execute", input)
				var execution ideasdata.Execution
				sqltest.Require(t, json.Unmarshal(raw, &execution))
				async := kind == ideas.StaticBuild || kind == ideas.DynamicBuild
				want := ideasdata.Completed
				if async {
					want = ideasdata.Building
				}
				if status != 201 || execution.Status != want || execution.UserMessageID == "" || execution.AssistantMessageID == "" || (execution.App.ID == "") != async {
					t.Fatalf("HTTP contract %s %d %s", kind, status, raw)
				}
				executions = append(executions, execution)
				inputs = append(inputs, input)
				_, previewAfter := request("GET", "/api/v1/ideas/"+id, nil)
				if !bytes.Equal(preview, previewAfter) {
					t.Fatal("activation mutated preview")
				}
			}
			artifacts, e := s.Artifacts(ctx, executions[0].App.ID)
			sqltest.Require(t, e)
			if len(artifacts) != 1 {
				t.Fatal("current Markdown artifact missing")
			}
		}
		for i, execution := range executions {
			status, raw := request("POST", "/api/v1/ideas/"+execution.IdeaID+"/execute", inputs[i])
			var replay ideasdata.Execution
			sqltest.Require(t, json.Unmarshal(raw, &replay))
			if status != 201 || replay.ID != execution.ID || replay.App.ID != execution.App.ID {
				t.Fatal("cold replay duplicated execution", status, string(raw))
			}

		}
		deadline = time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var workState string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, w.ID).Scan(&workState))
			if workState == "completed" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		var workState string
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, w.ID).Scan(&workState))
		if workState != "completed" {
			t.Fatal("feed checkpoint did not recover", workState)
		}
		var posts int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, w.ID).Scan(&posts))
		if posts != 0 {
			t.Fatal("changed memory checkpoint published after restart", posts)
		}
		messages, e := s.Messages(ctx, primary.ID, 100)
		sqltest.Require(t, e)
		if len(messages) != 1 || messages[0].Text != "Keep this original message" {
			t.Fatal("original history altered", messages)
		}
		status, raw := request("POST", "/api/v1/ideas/"+baseline.IdeaID+"/execute", baselineInput)
		var baselineReplay ideasdata.Execution
		sqltest.Require(t, json.Unmarshal(raw, &baselineReplay))
		if status != 201 || baselineReplay.ID != baseline.ID || baselineReplay.App.ID != baseline.App.ID {
			t.Fatal("restart changed completed execution receipt", status, string(raw))
		}
		afterArtifacts, e := s.Artifacts(ctx, baseline.App.ID)
		sqltest.Require(t, e)
		afterJSON, e := json.Marshal(afterArtifacts)
		sqltest.Require(t, e)
		if !bytes.Equal(baselineJSON, afterJSON) {
			t.Fatal("restart changed current artifact metadata")
		}
		status, raw = request("GET", "/api/v1/sessions/"+baseline.App.ID+"/artifacts/"+baselineArtifacts[0].ID+"/content", nil)
		if status != 200 || !bytes.Contains(raw, []byte("独立验收的完整文档")) {
			t.Fatal("restart lost current artifact content", status)
		}
		if manifest := os.Getenv("SPROUT_R10_ASSET_MANIFEST"); manifest != "" {
			raw, e := os.ReadFile(manifest)
			sqltest.Require(t, e)
			var expected map[string]string
			sqltest.Require(t, json.Unmarshal(raw, &expected))
			if len(expected) != 20 {
				t.Fatal("wrong formal asset manifest count", len(expected))
			}
			actual := map[string]string{}
			for name, want := range expected {
				path := name
				if name == "index.html" {
					path = ""
				}
				status, body := request("GET", "/"+path, nil)
				got := fmt.Sprintf("%x", sha256.Sum256(body))
				if status != 200 || got != want {
					t.Fatal("formal asset changed", name, status, got)
				}
				actual[name] = got
			}
			raw, e = json.MarshalIndent(actual, "", "  ")
			sqltest.Require(t, e)
			sqltest.Require(t, os.WriteFile(filepath.Join(root, "candidate-http-assets.json"), raw, 0600))
		}
		t.Logf("daemon run %d passed: current schema restart, four builds, source history, stale memory final rejection, HTTP replay and durable state", run)
		stop()
	}
	listener, err = net.Listen("tcp", "127.0.0.1:62810")
	sqltest.Require(t, err)
	listener.Close()
}
