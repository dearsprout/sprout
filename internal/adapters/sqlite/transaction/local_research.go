package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Display readers use a stable read-only snapshot. They do not participate in
// source lock ordering with writers. Publication and activation keep row locks.
// SQLite readers have a consistent snapshot, and write transactions acquire the
// database write reservation before evaluating any authorization/source state.
func localSourceLock(tx *common.Tx, tables string) string { return "" }

func localSourceCacheKey(sid, id string) string { return proactivitydata.Digest([]string{sid, id}) }

func LocalResearchCurrent(ctx context.Context, tx *common.Tx, sid string, r *proactivitydata.LocalResearch) error {
	return checkLocalSources(ctx, tx, sid, r, false)
}

// Only the in-flight observer can keep reading a real earlier revision.
// Published cards still require their exact sources, including goal versions.
func ObservationSourcesCurrent(ctx context.Context, tx *common.Tx, sid string, r *proactivitydata.LocalResearch) error {
	return checkLocalSources(ctx, tx, sid, r, true)
}

func checkLocalSources(ctx context.Context, tx *common.Tx, sid string, r *proactivitydata.LocalResearch, allowRevision bool) error {
	if !r.Valid(sid) {
		return recorderr.ErrInvalid
	}
	cache := map[string]*proactivitydata.LocalSource{}
	if t := common.TransactionMetadata(tx); t != nil {
		if t.LocalSources == nil {
			t.LocalSources = cache
		} else {
			cache = t.LocalSources
		}
	}
	sources := r.Sources()
	pending := map[string]bool{}
	var messageIDs, goalIDs, progressGoals, progressIDs []string
	for _, source := range sources {
		key := localSourceCacheKey(sid, source.ID)
		if _, ok := cache[key]; ok || pending[key] {
			continue
		}
		pending[key] = true
		switch source.Kind {
		case "messages":
			messageIDs = append(messageIDs, source.Message.ID)
		case "goals":
			goalIDs = append(goalIDs, source.Goal.ID)
		case "progress":
			progressGoals = append(progressGoals, source.Progress.GoalID)
			progressIDs = append(progressIDs, source.Progress.ID)
		}
	}
	// A nil value remembers an absent/hidden/deleted source, never an admission.
	for key := range pending {
		cache[key] = nil
	}
	if len(messageIDs) > 0 {
		if metadata := common.TransactionMetadata(tx); metadata != nil {
			metadata.SourceQueries++
		}
		rows, err := tx.QueryContext(ctx, `/* local_research */ SELECT m.message_id,m.role,COALESCE(m.body,''),m.created_at
 FROM active_session_events se JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE se.session_id=?1 AND m.message_id IN (SELECT value FROM json_each(?2)) AND e.visibility='visible' AND m.role IN ('user','assistant') AND `+common.MessageNotForgotten+localSourceLock(tx, "se,m,e"), sid, common.JsonArray(messageIDs))
		if err != nil {
			return err
		}
		values, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.Message, error) {
			var v proactivitydata.Message
			err := row.Scan(&v.ID, &v.Role, &v.Text, common.TimeInto(&v.At))
			return v, err
		})
		if err != nil {
			return err
		}
		for _, v := range values {
			source := proactivitydata.LocalMessageSource(sid, v)
			cache[localSourceCacheKey(sid, source.ID)] = &source
		}
	}
	if len(goalIDs) > 0 {
		if metadata := common.TransactionMetadata(tx); metadata != nil {
			metadata.SourceQueries++
		}
		rows, err := tx.QueryContext(ctx, `/* local_research */ SELECT `+GoalColumns+` FROM active_goals WHERE session_id=?1 AND goal_id IN (SELECT value FROM json_each(?2))`+localSourceLock(tx, ""), sid, common.JsonArray(goalIDs))
		if err != nil {
			return err
		}
		values, err := common.CollectRows(rows, func(row common.Scanner) (goalsdata.Goal, error) { return ScanGoal(row) })
		if err != nil {
			return err
		}
		for _, v := range values {
			source := proactivitydata.LocalGoalSource(sid, v)
			cache[localSourceCacheKey(sid, source.ID)] = &source
		}
	}
	if len(progressIDs) > 0 {
		if metadata := common.TransactionMetadata(tx); metadata != nil {
			metadata.SourceQueries++
		}
		rows, err := tx.QueryContext(ctx, `/* local_research */ SELECT ge.goal_id,ge.entry_id,ge.body,ge.created_at
 FROM active_goal_entries ge JOIN active_goals g USING(session_id,goal_id)
 JOIN (SELECT j0.value AS goal_id,j1.value AS entry_id FROM json_each(?2) j0 JOIN json_each(?3) j1 ON j1.key=j0.key) AS wanted ON ge.goal_id=wanted.goal_id AND ge.entry_id=wanted.entry_id
 WHERE ge.session_id=?1`+localSourceLock(tx, "ge,g"), sid, common.JsonArray(progressGoals), common.JsonArray(progressIDs))
		if err != nil {
			return err
		}
		values, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.GoalProgress, error) {
			var v proactivitydata.GoalProgress
			err := row.Scan(&v.GoalID, &v.ID, &v.Body, common.TimeInto(&v.At))
			return v, err
		})
		if err != nil {
			return err
		}
		for _, v := range values {
			source := proactivitydata.LocalProgressSource(sid, v)
			cache[localSourceCacheKey(sid, source.ID)] = &source
		}
	}
	for _, source := range sources {
		current := cache[localSourceCacheKey(sid, source.ID)]
		if allowRevision && current != nil && source.Goal != nil && current.Goal != nil && current.Goal.Revision > source.Goal.Revision {
			if err := goalTransitionChain(ctx, tx, sid, source, *current, nil); err != nil {
				return err
			}
			continue
		}
		if current == nil || current.Digest != source.Digest || proactivitydata.Digest(current) != proactivitydata.Digest(source) {
			return recorderr.ErrConflict
		}
	}
	return nil
}
