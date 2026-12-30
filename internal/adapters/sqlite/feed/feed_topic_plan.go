package feed

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const feedTopicPlanQuery = `SELECT questions_json FROM feed_prompt_query_plan WHERE singleton
	AND prompt_sha256=?1 AND testimony_sha256=?2 AND composer_version=?3`

func readFeedTopicPlan(row common.Scanner) ([]feeddata.PublicQuestion, error) {
	var questions []feeddata.PublicQuestion
	err := row.Scan(common.JsonInto(&questions))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return questions, err
}

func (s *FeedStore) FeedTopicPlan(ctx context.Context, key feeddata.TopicPlanKey) ([]feeddata.PublicQuestion, error) {
	return readFeedTopicPlan(s.Pool.QueryRowContext(ctx, feedTopicPlanQuery,
		common.SHA256Bind(key.PromptSHA256[:]), common.SHA256Bind(key.TestimonySHA256[:]), key.ComposerVersion))
}

func (s *FeedStore) QueueFeedTopicPlan(ctx context.Context, plan feeddata.TopicPlan, candidates []string) error {
	key := plan.Key
	if len(candidates) == 0 || key.ComposerVersion != feeddata.TopicComposerVersion || !plan.Approves(plan.Questions) {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		var prompt string
		var pendingBrief bool
		if err := tx.QueryRowContext(ctx, `SELECT prompt, COALESCE(pending_revision=revision,false)
			FROM feed_preferences WHERE singleton`).Scan(&prompt, &pendingBrief); err != nil {
			return err
		}
		if key.PromptSHA256 != feeddata.TopicPromptDigest(prompt) || pendingBrief {
			return nil
		}
		questions, err := readFeedTopicPlan(tx.QueryRowContext(ctx, feedTopicPlanQuery,
			common.SHA256Bind(key.PromptSHA256[:]), common.SHA256Bind(key.TestimonySHA256[:]), key.ComposerVersion))
		if err != nil || plan.Approves(questions) {
			return err
		}
		workInput := key.WorkInput()
		var queued bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM active_work_items WHERE kind=?1 AND status IN ('queued','running')
				AND metadata_json->>'text'=?2
			UNION ALL
			SELECT 1 FROM feed_runs f JOIN active_work_items w USING(work_id)
				WHERE w.status='queued' AND f.prompt_snapshot=?3 AND f.trigger_kind IN ('scheduled','brief_changed','visit'))`,
			feeddata.TopicPlanWorkKind, workInput, prompt).Scan(&queued); err != nil || queued {
			return err
		}
		var sessionID string
		if err := tx.QueryRowContext(ctx, transaction.FeedPrimaryQuery).Scan(&sessionID); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		var work workdata.Work
		return transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: sessionID, Kind: feeddata.TopicPlanWorkKind,
			Text: workInput, ModelRequest: &workdata.ModelRequest{Candidates: candidates}}, &work)
	})
}

func (s *FeedStore) SaveFeedTopicPlan(ctx context.Context, work workdata.Work, plan feeddata.TopicPlan) error {
	if work.Kind != feeddata.TopicPlanWorkKind || plan.Key.ComposerVersion != feeddata.TopicComposerVersion ||
		!plan.Approves(plan.Questions) {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var current string
		if work.Text != plan.Key.WorkInput() {
			return recorderr.ErrInvalid
		}
		if err := tx.QueryRowContext(ctx, `SELECT prompt FROM feed_preferences WHERE singleton`).Scan(&current); err != nil {
			return err
		}
		if feeddata.TopicPromptDigest(current) != plan.Key.PromptSHA256 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO feed_prompt_query_plan
			(prompt_sha256,testimony_sha256,composer_version,questions_json) VALUES (?1,?2,?3,?4)
			ON CONFLICT (singleton) DO UPDATE SET prompt_sha256=EXCLUDED.prompt_sha256,
				testimony_sha256=EXCLUDED.testimony_sha256,composer_version=EXCLUDED.composer_version,
				questions_json=EXCLUDED.questions_json,composed_at=utc_now()
			WHERE (feed_prompt_query_plan.prompt_sha256, feed_prompt_query_plan.testimony_sha256,
				feed_prompt_query_plan.composer_version, feed_prompt_query_plan.questions_json)
			IS DISTINCT FROM (EXCLUDED.prompt_sha256, EXCLUDED.testimony_sha256, EXCLUDED.composer_version, EXCLUDED.questions_json)`,
			common.SHA256Bind(plan.Key.PromptSHA256[:]), common.SHA256Bind(plan.Key.TestimonySHA256[:]), plan.Key.ComposerVersion, common.JsonBind(plan.Questions))
		return err
	})
}
