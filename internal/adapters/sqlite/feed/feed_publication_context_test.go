package feed_test

import (
	"encoding/json"
	"errors"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feedstore "github.com/dearsprout/sprout/internal/adapters/sqlite/feed"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"testing"
)

func TestFeedScopedPublicationKeepsOnlyCurrentDraftDependencies(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	keepGoal, err := store.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "A still relevant goal."})
	sqltest.Require(t, err)
	dropGoal, err := store.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "Another goal later withdrawn."})
	sqltest.Require(t, err)
	old, removed := "goal:"+primary.ID+":"+keepGoal.ID, "goal:"+primary.ID+":"+dropGoal.ID
	var run feeddata.Run
	sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
		var err error
		run, err = feedstore.SubmitFeedRun(ctx, tx, feeddata.RunRequest{ID: recorderr.NewID(), SessionID: primary.ID, Instruction: feeddata.ScheduledBrief, Model: "fixture"}, feedstore.FeedAdmission{Trigger: feeddata.TriggerBriefChanged})
		return err
	}))
	work := sqltest.LeaseFeed(t, store, run)
	plan, err := store.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	if plan.ReaderContext == nil || len(plan.ReaderContext.Items) != 2 {
		t.Fatalf("invalid reader context snapshot: %+v", plan.ReaderContext)
	}

	keep := feeddata.Draft{Title: "Still supported", Body: "The fact remains relevant.", Why: "A relevant topic."}
	drop := feeddata.Draft{Title: "Withdrawn evidence", Body: "This interest was withdrawn.", Why: "An obsolete topic."}
	sqltest.SaveScopedEditorialCheckpoint(t, store, work, plan, map[string]any{"stories": []any{
		map[string]any{"draft": keep, "assignment": map[string]any{"relevantContextIds": []string{old}}},
		map[string]any{"draft": drop, "assignment": map[string]any{"relevantContextIds": []string{removed}}},
	}})
	completed := goalsdata.Completed
	_, err = store.UpdateGoal(ctx, primary.ID, dropGoal.ID, goalsdata.Change{Revision: dropGoal.Revision, Status: &completed})
	sqltest.Require(t, err)
	publication, err := json.Marshal(feeddata.Publication{Drafts: []feeddata.Draft{keep, drop}})
	sqltest.Require(t, err)
	sqltest.Require(t, store.Finish(ctx, work, string(publication), ""))
	settled, err := fixtureRun(store, ctx, work.ID)
	sqltest.Require(t, err)
	if settled.State != "ready" || len(settled.PostIDs) != 1 {
		t.Fatalf("publication did not preserve the one supported draft: %+v", settled)
	}
	post, err := store.FeedPost(ctx, settled.PostID)
	sqltest.Require(t, err)
	if !slices.Contains(settled.Warnings, "publication_reader_context_changed") || settled.TerminalReason != "" {
		t.Fatalf("partial rejection diagnostics missing: %+v", settled)
	}
	if post.Title != keep.Title {
		t.Fatalf("unexpected draft survived permission re-check: %+v", post)
	}
}

// Publication binds to the frozen catalog; it does not reinterpret topic prose.
func TestFeedPublicationScopeAndContext(t *testing.T) {
	for _, scenario := range []string{"current", "explicit_brief", "changed_draft", "preferences_changed", "memory_changed", "empty_editorial"} {
		t.Run(scenario, func(t *testing.T) {
			store, ctx := sqltest.Database(t)
			primary, err := store.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			memory := "Reader context before generation."
			store.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
				return proactivitydata.UserContext{Memory: memory}, nil
			})
			if scenario == "explicit_brief" {
				_, err = store.Pool.ExecContext(ctx, `UPDATE feed_preferences SET prompt='AI 大模型动态',revision=1`)
				sqltest.Require(t, err)
			}
			var run feeddata.Run
			sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
				var err error
				run, err = feedstore.SubmitFeedRun(ctx, tx, feeddata.RunRequest{ID: recorderr.NewID(), SessionID: primary.ID, Instruction: feeddata.ScheduledBrief, Model: "fixture"}, feedstore.FeedAdmission{Trigger: feeddata.TriggerRegenerate})
				return err
			}))
			work := sqltest.LeaseFeed(t, store, run)
			plan, err := store.FeedEditorialPlan(ctx, work)
			sqltest.Require(t, err)
			draft := feeddata.Draft{Title: "Approved editorial", Body: "A source-backed story.", Why: "Relevant to the reader.", SourceURL: "https://original.example/story"}
			assignment := map[string]any{"beat": "web"}
			if scenario == "memory_changed" {
				assignment["relevantContextIds"] = []string{plan.ReaderContext.Items[0].ID}
			}
			story := map[string]any{"draft": draft, "assignment": assignment}
			invalid := false
			switch scenario {
			case "changed_draft":
				draft.Body = "An unreviewed replacement."
				invalid = true
			}
			sqltest.SaveScopedEditorialCheckpoint(t, store, work, plan, map[string]any{"stories": []any{story}, "warnings": []string{"taste_preparation_failed"}})
			warning := ""
			switch scenario {
			case "preferences_changed":
				_, err = store.Pool.ExecContext(ctx, `UPDATE feed_preferences SET revision=revision+1`)
				sqltest.Require(t, err)
				warning = "publication_preferences_changed"
			case "memory_changed":
				memory = "Reader context was withdrawn."
				warning = "publication_reader_context_changed"
			}
			publication := feeddata.Publication{Drafts: []feeddata.Draft{draft}}
			if scenario == "empty_editorial" {
				publication.Drafts = []feeddata.Draft{}
			}
			encoded, err := json.Marshal(publication)
			sqltest.Require(t, err)
			err = store.Finish(ctx, work, string(encoded), "")
			if invalid {
				if !errors.Is(err, recorderr.ErrInvalid) {
					t.Fatalf("invalid binding was accepted: %v", err)
				}
				var count int
				sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1 OR edition_work_id=?1`, run.ID).Scan(&count))
				if count != 0 {
					t.Fatalf("invalid publication persisted %d posts", count)
				}
				return
			}
			sqltest.Require(t, err)
			settled, err := fixtureRun(store, ctx, work.ID)
			sqltest.Require(t, err)
			if warning != "" {
				if len(settled.PostIDs) != 0 || settled.TerminalReason != "preferences_changed" || !slices.Contains(settled.Warnings, warning) || !slices.Contains(settled.Warnings, "taste_preparation_failed") {
					t.Fatalf("wrong rejection diagnostics: %+v", settled)
				}
			} else if scenario == "empty_editorial" {
				if len(settled.PostIDs) != 0 || settled.TerminalReason != "no_new_story" {
					t.Fatalf("wrong empty outcome: %+v", settled)
				}
			} else if len(settled.PostIDs) != 1 || settled.State != "ready" || settled.TerminalReason != "" {
				t.Fatalf("current draft was discarded: %+v", settled)
			}
		})
	}
}

func saveFeedPublicationFixture(t *testing.T, store *sqlite.Store, work workdata.Work, drafts []feeddata.Draft) {
	t.Helper()
	plan, err := store.FeedEditorialPlan(t.Context(), work)
	sqltest.Require(t, err)
	stories := make([]map[string]any, 0, len(drafts))
	for _, draft := range drafts {
		stories = append(stories, map[string]any{"draft": draft})
	}
	sqltest.SaveScopedEditorialCheckpoint(t, store, work, plan, map[string]any{"stories": stories})
}
