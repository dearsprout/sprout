package ideas_test

import (
	"encoding/json"
	"errors"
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
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/ideas/daily"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestPersonalizedIdeasImmutableOwnedExecution(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "旁聊", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	p := sqltest.PersonalizedFixture()
	p.Detail.Icon = "studio_microphone"
	apply := func(proposals []ideasdata.Proposal) error {
		return s.Write(ctx, func(tx *common.Tx) error {
			return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, proposals, time.Now())
		})
	}
	sqltest.Require(t, apply([]ideasdata.Proposal{p}))
	id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
	if id == ideasstore.PersonalizedIdeaID(side.ID, p.Key) {
		t.Fatal("idea IDs do not bind ownership")
	}
	before, err := s.IdeaDetail(ctx, id)
	sqltest.Require(t, err)
	p.Detail.Title = "Changed promise"
	p.Sections["checklist"] = "Unexpected replacement"
	sqltest.Require(t, apply([]ideasdata.Proposal{p}))
	sqltest.Require(t, apply(nil))
	if after, err := s.IdeaDetail(ctx, id); err != nil || after.Title != before.Title {
		t.Fatalf("published card changed: %+v %v", after, err)
	}
	if _, err := s.Pool.ExecContext(ctx, `UPDATE ideas SET sections_json='{}' WHERE idea_id=?1`, id); err == nil {
		t.Fatal("database allowed content mutation")
	}
	var eventCount int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_events WHERE session_id=?1`, primary.ID).Scan(&eventCount))
	if eventCount != 0 {
		t.Fatalf("preparing cards sent conversation events: %d", eventCount)
	}
	instance := httptest.NewServer(server.New(s, server.Config{}))
	defer instance.Close()
	response, err := instance.Client().Get(instance.URL + "/api/v1/ideas")
	sqltest.Require(t, err)
	var catalogue []ideasdata.Summary
	sqltest.Require(t, json.NewDecoder(response.Body).Decode(&catalogue))
	response.Body.Close()
	if response.StatusCode != http.StatusOK || len(catalogue) != 2 || catalogue[0].ID != id || before.Category != "生活规划" || catalogue[0].Category != before.Category || catalogue[1].Category != "学习成长" || catalogue[0].Icon != "studio_microphone" || catalogue[1].Icon != "open_book" || catalogue[1].ID != "short-story-practice" {
		t.Fatalf("wrong catalogue: %+v", catalogue)
	}
	response, err = instance.Client().Get(instance.URL + "/api/v1/ideas/" + id)
	sqltest.Require(t, err)
	var wireDetail ideasdata.Detail
	sqltest.Require(t, json.NewDecoder(response.Body).Decode(&wireDetail))
	response.Body.Close()
	if response.StatusCode != http.StatusOK || wireDetail.ID != id || wireDetail.Icon != catalogue[0].Icon || wireDetail.Title != before.Title {
		t.Fatalf("wrong wire detail: %+v", wireDetail)
	}
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	if restored, err := reopened.IdeaDetail(ctx, id); err != nil || restored.Title != before.Title || restored.Icon != "studio_microphone" {
		t.Fatalf("card not durable: %+v %v", restored, err)
	}
	input := ideasdata.ExecuteInput{SessionID: side.ID, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{"checklist"}}
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER test_personalized_rollback BEFORE INSERT ON idea_executions BEGIN SELECT RAISE(ABORT,'controlled late write failure'); END`)
	sqltest.Require(t, err)
	_, attemptErr := s.ExecuteIdea(ctx, id, input)
	_, err = s.Pool.ExecContext(ctx, `DROP TRIGGER test_personalized_rollback`)
	sqltest.Require(t, err)
	if attemptErr == nil {
		t.Fatal("expected late execution failure")
	}
	var leaked int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM artifacts`).Scan(&leaked))
	if leaked != 0 {
		t.Fatalf("failed activation leaked artifacts: %d", leaked)
	}
	rolledBack, err := s.Messages(ctx, side.ID, 100)
	sqltest.Require(t, err)
	if len(rolledBack) != 0 {
		t.Fatalf("failed activation leaked messages: %+v", rolledBack)
	}
	type result struct {
		execution ideasdata.Execution
		err       error
	}
	results := make(chan result, 3)
	for range 3 {
		go func() { execution, err := s.ExecuteIdea(ctx, id, input); results <- result{execution, err} }()
	}
	var first ideasdata.Execution
	for range 3 {
		got := <-results
		sqltest.Require(t, got.err)
		if first.ID == "" {
			first = got.execution
		} else if got.execution.ID != first.ID {
			t.Fatal("concurrent request created duplicate execution")
		}
	}
	icons, err := s.AppIconNames(ctx, []string{first.App.ID})
	sqltest.Require(t, err)
	if icons[first.App.ID] != "studio_microphone" {
		t.Fatal("app did not inherit idea icon")
	}
	artifacts, err := s.Artifacts(ctx, first.App.ID)
	sqltest.Require(t, err)
	if len(artifacts) != 1 {
		t.Fatalf("wrong artifact count: %+v", artifacts)
	}
	_, body, err := s.ArtifactContent(ctx, first.App.ID, artifacts[0].ID, false)
	sqltest.Require(t, err)
	if !strings.Contains(string(body), "查看天气") || strings.Contains(string(body), "公园") || strings.Contains(string(body), "Unexpected replacement") {
		t.Fatalf("wrong immutable selection: %s", body)
	}
	messages, err := s.Messages(ctx, side.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 3 || strings.Contains(messages[2].Text, "阅读") {
		t.Fatalf("unexpected activation messages: %+v", messages)
	}
	conflict := input
	conflict.ItemIDs = []string{"compare"}
	if _, err := s.ExecuteIdea(ctx, id, conflict); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("request mutation allowed: %v", err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE ideas SET is_active=false,retired_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE idea_id=?1`, id)
	sqltest.Require(t, err)
	if _, err := s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("retired card visible: %v", err)
	}
	replay, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if replay.ID != first.ID {
		t.Fatal("retiring broke request replay")
	}
	fresh := input
	fresh.RequestID = recorderr.NewID()
	if _, err := s.ExecuteIdea(ctx, id, fresh); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("retired card executable: %v", err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE ideas SET is_active=true,retired_at=NULL WHERE idea_id=?1`, id)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, primary.ID)
	sqltest.Require(t, err)
	if _, err := s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived primary card visible: %v", err)
	}
	if _, err := s.ExecuteIdea(ctx, id, fresh); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived primary card executable: %v", err)
	}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE session_settings SET is_primary=false,kind='side_chat' WHERE session_id=?1`, primary.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE session_settings SET is_primary=true,kind='chat' WHERE session_id=?1`, side.ID)
		return err
	}))
	list, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(list) != 1 || list[0].ID != "short-story-practice" {
		t.Fatalf("primary switch leaked old cards: %+v", list)
	}
	if _, err := s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("old primary card readable: %v", err)
	}
	if _, err := s.ExecuteIdea(ctx, id, fresh); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("old primary card executable: %v", err)
	}
	response, err = instance.Client().Get(instance.URL + "/api/v1/ideas/" + id)
	sqltest.Require(t, err)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("old primary detail exposed over HTTP: %d", response.StatusCode)
	}
}

func TestPersonalizedIdeasBatchRollback(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	p := sqltest.PersonalizedFixture()
	invalid := sqltest.PersonalizedFixture()
	invalid.Key = "second"
	invalid.Sections = nil
	err = s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, []ideasdata.Proposal{p, invalid}, time.Now())
	})
	if !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("invalid batch accepted: %v", err)
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM ideas`).Scan(&count))
	if count != 0 {
		t.Fatalf("partial batch committed: %d", count)
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, "non-owner", []ideasdata.Proposal{p}, time.Now())
	})
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("non-owner prepared ideas: %v", err)
	}
}

func TestCatalogRanksSharedEvidenceAndHidesDownVote(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	create := func(key, source string, age time.Duration) string {
		card := sqltest.PersonalizedFixture()
		card.Key = key
		card.EvidenceMessageIDs = []string{source}
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return ideasstore.ApplyProactiveIdeas(ctx, tx, main.ID, []ideasdata.Proposal{card}, time.Now().Add(-age))
		}))
		return ideasstore.PersonalizedIdeaID(main.ID, key)
	}
	original := create("first", "weekend", 3*time.Hour)
	related := create("another", "weekend", 2*time.Hour)
	other := create("different", "reading", time.Hour)
	list := func() []ideasdata.Summary {
		items, err := s.IdeaCatalog(ctx)
		sqltest.Require(t, err)
		return items
	}
	if got := list(); len(got) != 4 || got[0].ID != other {
		t.Fatal(got)
	}
	sqltest.Require(t, s.FeedbackIdea(ctx, original, ideasdata.FeedbackInput{Kind: "feedback_up"}))
	if got := list(); len(got) != 4 || got[0].ID != related || got[1].ID != other {
		t.Fatal(got)
	}
	sqltest.Require(t, s.FeedbackIdea(ctx, original, ideasdata.FeedbackInput{Kind: "feedback_down"}))
	if got := list(); len(got) != 3 || got[0].ID != other || got[2].ID != related {
		t.Fatal(got)
	}
}

func TestCalendarIdeaExpiry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	at := time.Now().UTC().Add(-48 * time.Hour)
	p := sqltest.PersonalizedFixture()
	p.EvidenceMessageIDs = nil
	packet := data.Packet{SessionID: primary.ID, ObservedAt: at, LocalTime: at.Format(time.RFC3339)}
	check := func() error { return packet.Validate(data.Proposal{Ideas: []ideasdata.Proposal{p}}) }
	p.SceneDate = at.Format(time.DateOnly)
	if check() == nil {
		t.Fatal("missing expiry")
	}
	expiry := at.Add(time.Hour)
	p.Detail.ExpiresAt = &expiry
	sqltest.Require(t, check())
	raw, err := json.Marshal(data.Proposal{Ideas: []ideasdata.Proposal{p}})
	sqltest.Require(t, err)
	prepared, rejected := daily.FilterPreparation(packet, raw)
	if len(rejected) > 0 || len(prepared.Ideas) != 1 || prepared.Ideas[0].Detail.ExpiresAt == nil {
		t.Fatal("calendar proposal rejected", rejected)
	}
	p.SceneDate = expiry.Add(24 * time.Hour).Format(time.DateOnly)
	if check() == nil {
		t.Fatal("wrong local date")
	}
	p.SceneDate = at.Format(time.DateOnly)
	live := p
	live.Key = "next-weekend"
	future := time.Now().Add(48 * time.Hour)
	live.Detail.ExpiresAt = &future
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeasWithConnectors(ctx, tx, primary.ID, []ideasdata.Proposal{p, live}, at, packet)
	}))
	id := ideasstore.PersonalizedIdeaID(primary.ID, p.Key)
	if _, err := s.IdeaDetail(ctx, id); err == nil {
		t.Fatal("expired idea visible before sweep")
	}
	sqltest.Require(t, s.TickIdeasAt(ctx, nil, time.Now()))
	var retired bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT NOT is_active AND retired_at IS NOT NULL FROM ideas WHERE idea_id=?1`, id).Scan(&retired))
	if !retired {
		t.Fatal("not retired")
	}
	_, err = s.IdeaDetail(ctx, ideasstore.PersonalizedIdeaID(primary.ID, live.Key))
	sqltest.Require(t, err)
}
