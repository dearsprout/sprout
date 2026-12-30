package chat

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
)

func (s *ChatStore) ChooseQuickReply(ctx context.Context, sessionID, messageID, choiceID, installationID string, model workdata.ModelRequest) (workdata.Work, error) {
	var work workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error {
		var seq int64
		var options []byte
		var selectedID, responseID string
		err := tx.QueryRowContext(ctx, `SELECT qr.event_seq, qr.options_json, COALESCE(qr.selected_option_id,''), COALESCE(qr.response_work_id,'')
			FROM active_quick_replies qr
			JOIN active_messages m USING(event_seq)
			JOIN active_sessions s USING(session_id)
			WHERE qr.session_id=?1 AND m.message_id=?2 AND m.role='assistant' AND s.archived_at IS NULL`,
			sessionID, messageID).Scan(&seq, &options, &selectedID, &responseID)
		if err != nil {
			return transaction.Missing(err)
		}
		var registered []chatdata.QuickReplyOption
		if err := json.Unmarshal(options, &registered); err != nil {
			return err
		}
		i := slices.IndexFunc(registered, func(option chatdata.QuickReplyOption) bool { return option.ID == choiceID })
		if i == -1 {
			return recorderr.ErrNotFound
		}
		if selectedID != "" {
			if selectedID != choiceID {
				return recorderr.ErrConflict
			}
			work, err = transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1", responseID))
			if err != nil {
				return err
			}
			return model.CheckRetry(work.Model)
		}
		input := workdata.Submission{ID: recorderr.NewID(), SessionID: sessionID, Kind: workdata.KindChat, Text: registered[i].Text, DeviceBinding: workdata.DeviceBinding{InstallationID: installationID}, ModelRequest: &model}
		if err := transaction.Submit(ctx, tx, input, &work); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE quick_replies SET selected_option_id=?2,response_work_id=?3 WHERE event_seq=?1`, seq, choiceID, work.ID); err != nil {
			return err
		}
		return transaction.MessageUpdated(ctx, tx, sessionID, work.ID, messageID, nil)
	})
	return work, err
}
