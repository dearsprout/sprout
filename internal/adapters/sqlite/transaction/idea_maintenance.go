package transaction

import (
	"context"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Only the effective private derivation changes. The published contract stays
// immutable and all original item IDs retain their original meaning.
const EffectiveIdeaLocal = `COALESCE((SELECT r.effective_local_json FROM idea_reconciliations r WHERE r.idea_id=i.idea_id ORDER BY r.reconciliation_seq DESC LIMIT 1),i.local_research_json)`

func RecordGoalTransition(ctx context.Context, tx *common.Tx, sid string, before, after goalsdata.Goal, origin, workID string) error {
	if before.ID != after.ID || after.Revision != before.Revision+1 {
		return recorderr.ErrConflict
	}
	var work any
	if workID != "" {
		work = workID
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO goal_transitions(session_id,goal_id,target_revision,before_goal_sha256,after_goal_sha256,before_goal_json,after_goal_json,origin,work_id)
 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9)`, sid, after.ID, after.Revision, proactivitydata.LocalGoalSource(sid, before).Digest, proactivitydata.LocalGoalSource(sid, after).Digest, common.JsonBind(before), common.JsonBind(after), origin, work)
	return err
}

func goalTransitionChain(ctx context.Context, tx *common.Tx, sid string, old, current proactivitydata.LocalSource, accept func(goalsdata.Goal, goalsdata.Goal) bool) error {
	if old.Goal == nil || current.Goal == nil || old.Goal.ID != current.Goal.ID || current.Goal.Revision <= old.Goal.Revision || current.Goal.Revision-old.Goal.Revision > 32 {
		return recorderr.ErrConflict
	}
	rows, err := tx.QueryContext(ctx, `SELECT target_revision,before_goal_sha256,after_goal_sha256,before_goal_json,after_goal_json FROM goal_transitions WHERE session_id=?1 AND goal_id=?2 AND target_revision>?3 AND target_revision<=?4 ORDER BY target_revision`, sid, old.Goal.ID, old.Goal.Revision, current.Goal.Revision)
	if err != nil {
		return err
	}
	defer rows.Close()
	revision, digest := old.Goal.Revision, old.Digest
	for rows.Next() {
		var target int64
		var previous, next string
		var before, after goalsdata.Goal
		if err = rows.Scan(&target, &previous, &next, common.JsonInto(&before), common.JsonInto(&after)); err != nil {
			return err
		}
		if target != revision+1 || previous != digest || before.Revision != revision || after.Revision != target || before.ID != old.Goal.ID || after.ID != old.Goal.ID || proactivitydata.LocalGoalSource(sid, before).Digest != previous || proactivitydata.LocalGoalSource(sid, after).Digest != next || accept != nil && !accept(before, after) {
			return recorderr.ErrConflict
		}
		revision, digest = target, next
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if revision != current.Goal.Revision || digest != current.Digest {
		return recorderr.ErrConflict
	}
	return nil
}

// Reuse the bounded source cache populated by exact validation. Only proven
// goal evolution can enter a new semantic review; other stale sources cannot.
func MaintenanceSources(ctx context.Context, tx *common.Tx, sid string, original *proactivitydata.LocalResearch) (*proactivitydata.LocalResearch, bool, error) {
	if original == nil || !original.Valid(sid) {
		return nil, false, recorderr.ErrConflict
	}
	err := LocalResearchCurrent(ctx, tx, sid, original)
	if err == nil {
		return original, false, nil
	}
	if !errors.Is(err, recorderr.ErrConflict) {
		return nil, false, err
	}
	next := *original
	next.Searches = append([]proactivitydata.LocalSearch{}, original.Searches...)
	changed := false
	refresh := func(sources []proactivitydata.LocalSource) ([]proactivitydata.LocalSource, error) {
		out := append([]proactivitydata.LocalSource{}, sources...)
		for i, source := range sources {
			current := common.TransactionMetadata(tx).LocalSources[localSourceCacheKey(sid, source.ID)]
			if current == nil {
				return nil, recorderr.ErrConflict
			}
			if proactivitydata.Digest(source) == proactivitydata.Digest(*current) {
				continue
			}
			if err := goalTransitionChain(ctx, tx, sid, source, *current, goalsdata.MaintenanceEvolution); err != nil {
				return nil, err
			}
			out[i] = *current
			changed = true
		}
		return out, nil
	}
	if next.Baseline, err = refresh(original.Baseline); err != nil {
		return nil, false, err
	}
	if next.ReviewSources, err = refresh(original.ReviewSources); err != nil {
		return nil, false, err
	}
	for i := range next.Searches {
		if next.Searches[i].Sources, err = refresh(original.Searches[i].Sources); err != nil {
			return nil, false, err
		}
	}
	return &next, changed, LocalResearchCurrent(ctx, tx, sid, &next)
}
