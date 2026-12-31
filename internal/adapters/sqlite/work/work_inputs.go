package work

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/activity"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// SubmitWorkInput records a user message for an existing active work item.
// The initiating chat message and its request/worker identity are kept intact.
func (s *WorkStore) SubmitWorkInput(ctx context.Context, sessionID, workID, requestID, text string, stickers ...string) (workdata.Work, error) {
	var stickerID string
	if len(stickers) > 1 {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	if len(stickers) == 1 {
		stickerID = stickers[0]
	}
	if sessionID == "" || workID == "" || requestID == "" || strings.TrimSpace(text) == "" && stickerID == "" || len(text) > 200_000 {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	var work workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		work, err = transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+`
			WHERE w.session_id=?1 AND w.work_id=?2 AND EXISTS(
				SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL
			)`, sessionID, workID))
		if err != nil {
			return transaction.Missing(err)
		}
		// Engineering-triggered root turns are not user requests. A real user
		// message must get its own ordinary root mailbox entry.
		if work.OnboardingPhase != "" {
			return recorderr.ErrConflict
		}
		if !work.AcceptsUserInput() {
			return recorderr.ErrNotFound
		}
		var previousWork, previousText, previousSticker string
		err = tx.QueryRowContext(ctx, `SELECT work_id,coalesce(original_text,text),coalesce(sticker_id,'') FROM work_inputs LEFT JOIN work_input_stickers USING(request_id) WHERE request_id=?1`, requestID).Scan(&previousWork, &previousText, &previousSticker)
		if err == nil {
			if previousWork != workID || previousText != text || previousSticker != stickerID {
				return recorderr.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var taken bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM work_items WHERE work_id=?1)", requestID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return recorderr.ErrConflict
		}
		if work.State != "queued" && work.State != "running" {
			return recorderr.ErrConflict
		}
		if work.DelegationRole == workdata.DelegationAppBuilder && work.Resume != nil && work.Resume.Cursor.Completed {
			return recorderr.ErrConflict
		}
		modelText := text
		var ref chatdata.Card
		if stickerID != "" {
			ref, err = transaction.StickerReference(ctx, tx, stickerID)
			if err != nil {
				return err
			}
			modelText = stickerdata.InputText(text, ref)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO work_inputs(request_id,work_id,text) VALUES(?1,?2,?3)", requestID, workID, modelText); err != nil {
			return err
		}
		if err := appendDelegatedSources(ctx, tx, work, webdata.SourceURLs(text)); err != nil {
			return err
		}
		if err := transaction.RevokeMatchingApprovals(ctx, tx, workID, "", true); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='queued',phase='admission',updated_at=utc_now() WHERE work_id=?1 AND phase=?2 AND status='running' AND lease_owner_id IS NULL`, workID, transaction.ProcessWaitPhase); err != nil {
			return err
		}
		if stickerID != "" {
			if _, err := tx.ExecContext(ctx, "INSERT INTO work_input_stickers(request_id,sticker_id,original_text) VALUES(?,?,?)", requestID, stickerID, text); err != nil {
				return err
			}
			_, err = transaction.AppendCardMessage(ctx, tx, sessionID, workID, chatdata.Message{Role: "user", Text: stickerdata.UserBody(text, stickerID), Cards: []chatdata.Card{ref}})
			return err
		}
		if err := transaction.AppendEvent(ctx, tx, sessionID, workID, "message.created", text, "user", nil); err != nil {
			return err
		}
		if work.InteractiveChat() && workdata.IsStopInput(text) {
			if err := activity.StopActivityTx(ctx, tx, workID); err != nil {
				return err
			}
			work.State = "cancelled"
		}
		return nil
	})
	if work.DelegationRecipientID != "" {
		work.Text, work.Result, work.Error = "后台子任务", "", ""
	}
	return work, err
}

func (s *WorkStore) WorkInputs(ctx context.Context, work workdata.Work, after int64) ([]workdata.WorkInput, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT i.input_seq,i.text,i.accepted_at,coalesce(s.sticker_id,''),COALESCE(json_extract(w.metadata_json,'$.inheritedSources'),'[]') FROM work_inputs i
		JOIN active_work_items w USING(work_id) LEFT JOIN work_input_stickers s USING(request_id)
		WHERE w.session_id=?1 AND w.work_id=?2 AND i.input_seq>?3
		ORDER BY i.input_seq LIMIT 20`, work.SessionID, work.ID, after)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (workdata.WorkInput, error) {
		var v workdata.WorkInput
		var id, sources string
		err := row.Scan(&v.Sequence, &v.Text, common.TimeInto(&v.AcceptedAt), &id, &sources)
		if err == nil {
			err = json.Unmarshal([]byte(sources), &v.SourceURLs)
		}
		if err == nil && id != "" {
			// Only a server-bound sticker row has a generated final JSON line.
			quote := v.Text[strings.LastIndexByte(v.Text, '\n')+1:]
			if err := json.Unmarshal([]byte(quote), &v.Sticker); err != nil || v.Sticker == nil || v.Sticker.ID != id {
				return v, recorderr.ErrInvalid
			}
		}
		return v, err
	})
}

// WaitWorkInput never consumes a message or advances a checkpoint. Subscribe
// before reading so input committed during prompt construction is also seen.
func (s *WorkStore) WaitWorkInput(ctx context.Context, id string, after int64) bool {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		changed := s.Changes.Inputs.Watch()
		var found bool
		if err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM work_inputs WHERE work_id=?1 AND input_seq>?2)
            OR EXISTS(SELECT 1 FROM active_work_items WHERE work_id=?1 AND status='cancelled')`, id, after).Scan(&found); err == nil && found {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		case <-ticker.C:
		}
	}
	return false
}
