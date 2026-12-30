package work

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *WorkStore) Submit(ctx context.Context, input workdata.Submission) (workdata.Work, error) {
	if input.AvatarOutcome != "" || input.ApprovalPurpose != "" || input.VoiceCallID != "" || input.BackgroundSilent || input.InheritedContext != "" || input.InheritedSources != "" || input.KindPolicy().QuietEvents || input.Kind == dynamicdata.TaskWorkKind ||
		input.PreviousRunID != "" || input.DelegationTaskID != "" || input.DelegationTitle != "" || input.DelegationRecipientID != "" || input.DelegationDepth != 0 || input.DelegationContinuation ||
		input.BrowserContext != "" || input.DelegationRole != "" || input.BrowserWindowID != "" || input.ScheduledPublicResearch || input.OnboardingPhase != "" {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	if input.ID == "" {
		input.ID = recorderr.NewID()
	}
	if input.Kind == "" {
		input.Kind = workdata.KindChat
	}
	var item workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error { return transaction.Submit(ctx, tx, input, &item) })
	return item, err
}

func ReadWork(row common.Scanner) (workdata.Work, error) {
	var raw json.RawMessage
	return transaction.ScanWork(row, &raw)
}

var listQuery = transaction.WorkSelect + ` WHERE w.session_id=?1 AND w.kind NOT IN ` + common.HiddenKinds + `
		ORDER BY w.created_at DESC,w.work_id DESC LIMIT 200`

var byIDQuery = transaction.WorkSelect + ` WHERE w.session_id=?1 AND w.work_id=?2 AND w.kind NOT IN ` + common.HiddenKinds

func (s *WorkStore) Work(ctx context.Context, sessionID string) ([]workdata.Work, error) {
	list, err := s.listWork(ctx, listQuery, sessionID)
	for index := range list {
		if list[index].OnboardingPhase != "" {
			list[index].Text = "首次引导"
			if list[index].OnboardingPhase == "tour_delivery" {
				list[index].Text = "功能介绍"
			}
		}
		if list[index].DelegationRecipientID != "" {
			list[index].Text = "后台子任务"
			list[index].Result = ""
			list[index].Error = ""
		}
	}
	return list, err
}

func (s *WorkStore) WorkByID(ctx context.Context, sessionID, id string) (workdata.Work, error) {
	work, err := transaction.ResumeWork(ctx, s.Pool, s.Pool.QueryRowContext(ctx, byIDQuery,
		sessionID, id))
	return work, transaction.Missing(err)
}

func (s *WorkStore) listWork(ctx context.Context, query string, args ...any) ([]workdata.Work, error) {
	rows, err := s.Pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []workdata.Work{}
	for rows.Next() {
		item, err := ReadWork(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *WorkStore) SaveObservation(ctx context.Context, work workdata.Work, data json.RawMessage) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		domain := "observation"
		if work.Kind == workdata.KindIdeas {
			domain = "ideas"
		}
		if !work.KindPolicy().Observation || !json.Valid(data) {
			return recorderr.ErrInvalid
		}
		if err = transaction.StoreDomain(ctx, tx, work.ID, domain, data); err != nil {
			return err
		}
		compact, err := json.Marshal(common.WorkCursor{Version: 11})
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE work_executions SET checkpoint_json=?2 WHERE work_id=?1", work.ID, string(compact)); err != nil {
			return err
		}
		return transaction.SaveRestartCursor(ctx, tx, agent, work, compact)
	})
}

func (s *WorkStore) ResetModelOutput(ctx context.Context, work workdata.Work) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_remove(metadata_json,'$.modelOutput'),updated_at=utc_now() WHERE work_id=?1`, work.ID); err != nil {
			return err
		}
		return nil
	})
}
