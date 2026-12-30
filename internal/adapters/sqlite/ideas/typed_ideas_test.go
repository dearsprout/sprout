package ideas_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestTypedIdeasPublishRealAppsAndRecover(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "发起方", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	proposals := []ideasdata.Proposal{sqltest.TypedIdeaFixture(t, ideas.StaticBuild), sqltest.TypedIdeaFixture(t, ideas.DynamicBuild)}
	// Memory-only relevance is persisted, without creating any user action.
	proposals[1].EvidenceMessageIDs = nil
	proposals[1].EvidenceContext = &ideasdata.ContextEvidence{Version: strings.Repeat("a", 64), Quote: "我偏好自己记录完成情况。"}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, proposals, time.Now())
	}))
	var visible, appsBefore int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_events`).Scan(&visible))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_settings WHERE kind='app'`).Scan(&appsBefore))
	if visible != 0 || appsBefore != 0 {
		t.Fatalf("preparation created output: events=%d apps=%d", visible, appsBefore)
	}
	for _, p := range proposals {
		id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
		if _, err := s.Pool.ExecContext(ctx, `UPDATE ideas SET build_spec_json='{}' WHERE idea_id=?1`, id); err == nil {
			t.Fatal("typed promise was mutable")
		}
	}
	var refs []string
	var contextEvidence ideasdata.ContextEvidence
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT source_refs_json,source_context_json FROM ideas WHERE idea_key=?1`, ideas.DynamicBuild).Scan(common.JsonInto(&refs), common.JsonInto(&contextEvidence)))
	if len(refs) != 0 || !strings.Contains(contextEvidence.Quote, "我偏好") {
		t.Fatalf("missing memory provenance: %+v %+v", refs, contextEvidence)
	}

	instance := httptest.NewServer(server.New(s, server.Config{}))
	defer instance.Close()
	var executions []ideasdata.Execution
	for _, p := range proposals {
		id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
		input := ideasdata.ExecuteInput{SessionID: side.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
		if p.Build.Kind == ideas.StaticBuild {
			input.Mode, input.ItemIDs = ideasdata.SelectedItems, []string{"checklist"}
		}
		raw, err := json.Marshal(input)
		sqltest.Require(t, err)
		response, err := instance.Client().Post(instance.URL+"/api/v1/ideas/"+id+"/execute", "application/json", strings.NewReader(string(raw)))
		sqltest.Require(t, err)
		var execution ideasdata.Execution
		sqltest.Require(t, json.NewDecoder(response.Body).Decode(&execution))
		response.Body.Close()
		if response.StatusCode != http.StatusCreated || execution.Status != ideasdata.Building || execution.App.ID != "" {
			t.Fatalf("unexpected admission %d %+v", response.StatusCode, execution)
		}
		completed := sqltest.CompleteIdeaBuild(t, s, ctx, execution)
		response, err = instance.Client().Post(instance.URL+"/api/v1/ideas/"+id+"/execute", "application/json", strings.NewReader(string(raw)))
		sqltest.Require(t, err)
		sqltest.Require(t, json.NewDecoder(response.Body).Decode(&execution))
		response.Body.Close()
		if execution.App.ID != completed.App.ID {
			t.Fatal("missing published app")
		}
		if response.StatusCode != http.StatusCreated || execution.Status != ideasdata.Completed || execution.App.ID == "" || execution.UserMessageID == "" || execution.AssistantMessageID == "" {
			t.Fatalf("changed existing client contract: %d %+v", response.StatusCode, execution)
		}
		executions = append(executions, execution)
		if execution.App.Icon == nil || execution.App.Icon.URL != "/api/v1/apps/"+execution.App.ID+"/_icon" || len(execution.App.Icon.ETag) != 64 {
			t.Fatalf("missing app icon: %+v", execution.App)
		}
		// Retry over the same transport so the live icon is checked too.
		retry, err := instance.Client().Post(instance.URL+"/api/v1/ideas/"+id+"/execute", "application/json", strings.NewReader(string(raw)))
		sqltest.Require(t, err)
		var replay ideasdata.Execution
		sqltest.Require(t, json.NewDecoder(retry.Body).Decode(&replay))
		retry.Body.Close()
		if retry.StatusCode != http.StatusCreated {
			t.Fatalf("retry status %d", retry.StatusCode)
		}
		replayJSON, err := json.Marshal(replay)
		sqltest.Require(t, err)
		executionJSON, err := json.Marshal(execution)
		sqltest.Require(t, err)
		if string(replayJSON) != string(executionJSON) {
			t.Fatalf("lost reply retry changed execution: %s / %s", replayJSON, executionJSON)
		}
		artifacts, err := s.Artifacts(ctx, execution.App.ID)
		sqltest.Require(t, err)
		if len(artifacts) != 0 {
			t.Fatal("typed build was replaced with Markdown")
		}
	}

	page, err := s.StaticPage(ctx, executions[0].App.ID, "")
	sqltest.Require(t, err)
	if body := string(page.Files["index.html"]); !strings.Contains(body, "选择的卡片") || strings.Contains(body, "未选中的卡片") {
		t.Fatalf("static selection or filter missing: %s", body)
	}
	dynamicID := executions[1].App.ID
	publication, err := s.DynamicPublication(ctx, dynamicID)
	sqltest.Require(t, err)
	call := dynamicdata.Call{Name: "add_item", ID: "item-once", Args: json.RawMessage(`{"title":"真实存储"}`)}
	first, created, err := s.ActOnDynamicApp(ctx, dynamicID, publication.Version, call)
	sqltest.Require(t, err)
	if !created {
		t.Fatal("dynamic action did not save")
	}
	second, created, err := s.ActOnDynamicApp(ctx, dynamicID, publication.Version, call)
	sqltest.Require(t, err)
	if created || second.Revision != first.Revision {
		t.Fatal("dynamic action replay duplicated state")
	}
	// A later build edits the activated app without replacing saved data.
	_, err = s.Submit(ctx, workdata.Submission{SessionID: side.ID, Kind: "chat", Text: "请把这个应用改名为修订后的工具。"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "typed-idea-editor", time.Minute)
	sqltest.Require(t, err)
	child, b, src := sqltest.BeginEdit(t, s, ctx, work, appsdata.Brief{AppID: dynamicID, Kind: "dynamic", Title: "修订后的工具", Request: work.Text})
	b, err = s.PublishAppBuild(ctx, child, b, src, appsdata.StaticPage{})
	sqltest.Require(t, err)
	sqltest.FinishBuild(t, s, ctx, child, b)
	publication, err = s.DynamicPublication(ctx, dynamicID)
	sqltest.Require(t, err)
	cold, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer cold.Close()
	query, err := cold.QueryDynamicApp(ctx, dynamicID, publication.Version, dynamicdata.Call{Name: "list_items"})
	sqltest.Require(t, err)
	if !strings.Contains(string(query.Data), "真实存储") || strings.Count(string(query.Data), "item-once") != 1 {
		t.Fatalf("cold query lost/duplicated data: %s", query.Data)
	}
	// A fresh activation in another eligible conversation creates its own state.
	other, err := s.ExecuteIdea(ctx, executions[1].IdeaID, ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: recorderr.NewID()})
	sqltest.Require(t, err)
	other = sqltest.CompleteIdeaBuild(t, s, ctx, other)
	otherPublication, err := s.DynamicPublication(ctx, other.App.ID)
	sqltest.Require(t, err)
	otherQuery, err := s.QueryDynamicApp(ctx, other.App.ID, otherPublication.Version, dynamicdata.Call{Name: "list_items"})
	sqltest.Require(t, err)
	if strings.Contains(string(otherQuery.Data), "真实存储") {
		t.Fatal("dynamic app state crossed activations")
	}
	if _, err := s.ExecuteIdea(ctx, executions[1].IdeaID, ideasdata.ExecuteInput{SessionID: other.App.ID, RequestID: recorderr.NewID()}); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("app initiated personalized activation: %v", err)
	}
	if _, err := sqltest.ReadIdeaFixture(s, ctx, executions[1].IdeaID, primary.ID, executions[1].ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("execution escaped originating conversation: %v", err)
	}
}

func TestTypedIdeasRollbackRejectionAndRequestIsolation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	p := sqltest.TypedIdeaFixture(t, ideas.DynamicBuild)
	apply := func(p ideasdata.Proposal) error {
		return s.Write(ctx, func(tx *common.Tx) error {
			return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, []ideasdata.Proposal{p}, time.Now())
		})
	}
	for _, test := range []struct {
		name   string
		mutate func(*ideasdata.Proposal)
	}{
		{"missing-material", func(p *ideasdata.Proposal) { p.Build.Materials = nil }},
		{"blank-material", func(p *ideasdata.Proposal) { p.Build.Materials["compare"] = "  " }},
		{"extra-material", func(p *ideasdata.Proposal) { p.Build.Materials["unknown"] = "unselected" }},
	} {
		bad := sqltest.TypedIdeaFixture(t, ideas.DynamicBuild)
		bad.Key = test.name
		test.mutate(&bad)
		if err := apply(bad); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("%s accepted: %v", test.name, err)
		}
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM ideas`).Scan(&count))
	if count != 0 {
		t.Fatal("invalid application entered catalogue")
	}
	sqltest.Require(t, apply(p))
	id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
	input := ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: recorderr.NewID()}
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER typed_test_rollback BEFORE INSERT ON idea_executions BEGIN SELECT RAISE(ABORT,'controlled late write failure'); END`)
	sqltest.Require(t, err)
	_, failed := s.ExecuteIdea(ctx, id, input)
	_, err = s.Pool.ExecContext(ctx, `DROP TRIGGER typed_test_rollback`)
	sqltest.Require(t, err)
	if failed == nil {
		t.Fatal("late activation failure expected")
	}
	for _, table := range []string{"apps", "app_publications", "idea_executions", "session_events"} {
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count))
		if count != 0 {
			t.Fatalf("rollback leaked %s: %d", table, count)
		}
	}
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_settings WHERE kind='app'`).Scan(&count))
	if count != 0 {
		t.Fatal("rollback leaked a app")
	}
	type result struct {
		value ideasdata.Execution
		err   error
	}
	results := make(chan result, 3)
	for range 3 {
		go func() { v, err := s.ExecuteIdea(ctx, id, input); results <- result{v, err} }()
	}
	var first ideasdata.Execution
	for range 3 {
		got := <-results
		sqltest.Require(t, got.err)
		if first.ID != "" && first.ID != got.value.ID {
			t.Fatal("concurrent confirmation duplicated execution")
		}
		first = got.value
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE ideas SET is_active=false,retired_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE idea_id=?1`, id)
	sqltest.Require(t, err)
	replay, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if replay.ID != first.ID {
		t.Fatal("retirement broke original request replay")
	}
	input.RequestID = recorderr.NewID()
	if _, err := s.ExecuteIdea(ctx, id, input); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("new request activated retired card: %v", err)
	}
	sqltest.CompleteIdeaBuild(t, s, ctx, first)
	for _, table := range []string{"apps", "app_publications", "idea_executions"} {
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(&count))
		if count != 1 {
			t.Fatalf("unexpected %s count: %d", table, count)
		}
	}
}

func TestTypedIdeasReinitializePreservesProvenance(t *testing.T) {
	s, owner, id, input := sqltest.CompletionIdeaFixture(t, "markdown")
	ctx := t.Context()
	sqltest.Require(t, s.Migrate(ctx))
	var sources []string
	var noLocalResearch bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT source_refs_json,local_research_json IS NULL FROM ideas WHERE idea_id=?`, id).Scan(common.JsonInto(&sources), &noLocalResearch))
	if len(sources) != 1 || sources[0] != "source-message" || !noLocalResearch {
		t.Fatalf("unexpected idea provenance: sources=%v noLocalResearch=%v", sources, noLocalResearch)
	}
	execution, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	artifacts, err := s.Artifacts(ctx, execution.App.ID)
	sqltest.Require(t, err)
	if len(artifacts) != 1 {
		t.Fatal("expected one Markdown artifact")
	}
	for _, column := range []string{"source_refs_json", "build_spec_json", "source_context_json", "local_research_json"} {
		if _, err := s.Pool.ExecContext(ctx, "UPDATE ideas SET "+column+"='{}' WHERE idea_id=?", id); err == nil || !strings.Contains(err.Error(), "published idea content is immutable") {
			t.Fatalf("expected immutable %s, got %v", column, err)
		}
	}
	newCard := sqltest.TypedIdeaFixture(t, ideas.DynamicBuild)
	newCard.EvidenceMessageIDs = nil
	newCard.EvidenceContext = &ideasdata.ContextEvidence{Version: strings.Repeat("b", 64), Quote: "喜欢阅读"}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, owner, []ideasdata.Proposal{newCard}, time.Now())
	}))
	_, err = s.ExecuteIdea(ctx, ideasstore.PersonalizedIdeaID(owner, newCard.Key), ideasdata.ExecuteInput{SessionID: owner, RequestID: recorderr.NewID()})
	sqltest.Require(t, err)
}
