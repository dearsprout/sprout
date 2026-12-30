package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const (
	maxSessionTitle   = 120
	maxGeneratedTitle = 48
)

func (s *ChatStore) StartSideChat(ctx context.Context, input chatdata.SessionInput, submission workdata.Submission) (workdata.SessionFirstMessage, error) {
	if submission.ID == "" || input.ID == "" || submission.SessionID != input.ID ||
		submission.Kind != workdata.KindChat || submission.ParentID != "" || submission.Scheduled ||
		strings.TrimSpace(submission.Text) == "" && len(submission.Attachments) == 0 && submission.StickerID == "" || strings.ContainsRune(submission.Text, 0) {
		return workdata.SessionFirstMessage{}, recorderr.ErrInvalid
	}
	input.Kind = chatdata.SessionSideChat
	input.Title = firstMessageTitle(submission.Text)
	if input.Title == "" {
		input.Title = "附件"
	}
	input, err := normalizeSessionInput(input)
	if err != nil {
		return workdata.SessionFirstMessage{}, err
	}
	var result workdata.SessionFirstMessage
	err = s.Write(ctx, func(tx *common.Tx) error {
		session, created, err := transaction.CreateSession(ctx, tx, input)
		if err != nil {
			return err
		}
		if !created {
			first, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+` JOIN active_session_settings p
				ON p.session_id=w.session_id AND p.first_work_id=w.work_id
				WHERE w.session_id=?1 AND w.work_id=?2`, input.ID, submission.ID))
			if errors.Is(err, sql.ErrNoRows) {
				return recorderr.ErrConflict
			}
			if err != nil {
				return err
			}
			if err := transaction.CheckSubmissionRetry(first.Submission, submission); err != nil {
				return err
			}
			result = workdata.SessionFirstMessage{Session: session, Work: first}
			return nil
		}
		if submission.StickerID != "" {
			ref, err := transaction.StickerReference(ctx, tx, submission.StickerID)
			if err != nil {
				return err
			}
			title := firstMessageTitle(submission.Text + " " + stickerdata.Label(ref.Title))
			if _, err = tx.ExecContext(ctx, "UPDATE session_settings SET title=? WHERE session_id=?", title, input.ID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session_settings SET first_work_id=?2,is_model_title_pending=true
			WHERE session_id=?1`, input.ID, submission.ID); err != nil {
			return err
		}
		if err := transaction.Submit(ctx, tx, submission, &result.Work); err != nil {
			return err
		}
		result.Session, err = transaction.ScanSession(tx.QueryRowContext(ctx, transaction.SessionByID, input.ID))
		if err != nil {
			return err
		}
		return transaction.AppendSessionEvent(ctx, tx, result.Session, "created")
	})
	return result, err
}

func firstMessageTitle(text string) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	count := 0
	for offset := range text {
		if count == maxGeneratedTitle {
			return strings.TrimSpace(text[:offset]) + "…"
		}
		count++
	}
	return text
}

func normalizeTitle(text string) (string, error) {
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && !unicode.IsSpace(r) }) {
		return "", recorderr.ErrInvalid
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || utf8.RuneCountInString(text) > maxSessionTitle {
		return "", fmt.Errorf("%w: session title must contain 1 to %d characters", recorderr.ErrInvalid, maxSessionTitle)
	}
	return text, nil
}

func (s *ChatStore) ChangeSession(ctx context.Context, id string, input chatdata.SessionChange) (chatdata.Session, error) {
	if input.Archived == nil && input.Pinned == nil && input.Title == nil ||
		input.Archived != nil && (input.Pinned != nil || input.Title != nil) || input.Pinned != nil && input.Title != nil {
		return chatdata.Session{}, fmt.Errorf("%w: exactly one of title, pinned, or archived is required", recorderr.ErrInvalid)
	}
	var result chatdata.Session
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		result, err = transaction.ScanSession(tx.QueryRowContext(ctx, transaction.SessionByID, id))
		if err != nil {
			return transaction.Missing(err)
		}
		if result.IsPrimary {
			return chatdata.ErrPrimarySessionProtected
		}
		switch result.Kind {
		case chatdata.SessionApp:
			if input.Title == nil {
				return fmt.Errorf("%w: apps only support title", recorderr.ErrInvalid)
			}
		case chatdata.SessionSideChat:
		default:
			return recorderr.ErrNotFound
		}
		var operation string
		switch {
		case input.Title != nil:
			title, err := normalizeTitle(*input.Title)
			if err != nil {
				return err
			}
			if result.Kind == chatdata.SessionApp && result.Title != title {
				if _, err := transaction.EnsureAppIcon(ctx, tx, id); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE session_settings SET title=?2,is_model_title_pending=false
				WHERE session_id=?1 AND (title IS DISTINCT FROM ?2 OR is_model_title_pending)`, id, title)
			if err != nil || result.Title == title {
				return err
			}
			if result.Kind == chatdata.SessionApp {
				tx.AppChanged(id, true)
			}
			result.Title, operation = title, "renamed"
		case input.Pinned != nil:
			if result.Archived {
				return recorderr.ErrConflict
			}
			if result.Pinned == *input.Pinned {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE session_settings SET pinned_at=CASE WHEN ?2 THEN utc_now() END
				WHERE session_id=?1`, id, *input.Pinned); err != nil {
				return err
			}
			result.Pinned, operation = *input.Pinned, "unpinned"
			if result.Pinned {
				operation = "pinned"
			}
		case input.Archived != nil:
			if result.Archived == *input.Archived {
				return nil
			}
			if *input.Archived {
				if err := requireIdleSession(ctx, tx, id); err != nil {
					return err
				}
				if err := moveSessionTasks(ctx, tx, id); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, "UPDATE session_settings SET pinned_at=NULL WHERE session_id=?1", id); err != nil {
					return err
				}
				result.Pinned = false
			}
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET archived_at=CASE WHEN ?2 THEN utc_now() END
				WHERE session_id=?1`, id, *input.Archived); err != nil {
				return err
			}
			result.Archived, operation = *input.Archived, "restored"
			if result.Archived {
				operation = "archived"
				tx.StopWatchers(id, "")
			}
		}
		return transaction.AppendSessionEvent(ctx, tx, result, operation)
	})
	return result, err
}

func requireIdleSession(ctx context.Context, tx *common.Tx, id string) error {
	var work, browser bool
	err := tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM active_work_items WHERE session_id=?1 AND status IN ('queued','running')),
		EXISTS (SELECT 1 FROM active_browser_runs WHERE session_id=?1 AND status IN ('starting','ready','waiting_for_user'))`,
		id).Scan(&work, &browser)
	if err != nil {
		return err
	}
	if browser {
		return fmt.Errorf("%w，请先关闭浏览器窗口。", chatdata.ErrSessionBusy)
	}
	if work {
		return fmt.Errorf("%w，请先停止工作或等待工作完成。", chatdata.ErrSessionBusy)
	}
	return nil
}

func (s *ChatStore) MovePinnedSideChat(ctx context.Context, id string, position chatdata.SideChatPinPosition) error {
	anchor, after, err := position.Anchor(id)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		session, err := transaction.ScanSession(tx.QueryRowContext(ctx, transaction.SessionByID, id))
		switch {
		case err != nil:
			return transaction.Missing(err)
		case session.IsPrimary:
			return chatdata.ErrPrimarySessionProtected
		case session.Kind != chatdata.SessionSideChat:
			return recorderr.ErrNotFound
		case session.Archived || !session.Pinned:
			return recorderr.ErrConflict
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.session_id FROM active_session_settings p
			JOIN active_sessions s USING(session_id)
			WHERE p.kind='side_chat' AND NOT p.is_primary AND s.archived_at IS NULL AND p.pinned_at IS NOT NULL`+sessionInventoryOrder)
		if err != nil {
			return err
		}
		pinned, err := common.CollectRows(rows, common.ScanScalar[string])
		if err != nil {
			return err
		}
		from, to := slices.Index(pinned, id), slices.Index(pinned, anchor)
		if from < 0 || to < 0 {
			return recorderr.ErrConflict
		}
		if after {
			to++
		}
		if from < to {
			to--
		}
		if from == to {
			return nil
		}
		pinned = slices.Insert(slices.Delete(pinned, from, from+1), to, id)
		if _, err := tx.ExecContext(ctx, `UPDATE session_settings AS p SET position=o.rank
			FROM (SELECT j0.value AS session_id,j0.key+1 AS rank FROM json_each(?1) j0) AS o
			WHERE p.session_id=o.session_id AND p.position IS DISTINCT FROM o.rank`, common.JsonArray(pinned)); err != nil {
			return err
		}
		return transaction.AppendSessionEvent(ctx, tx, session, "pin_reordered")
	})
}

func (s *ChatStore) SessionInventoryEvents(ctx context.Context, after int64) ([]chatdata.SessionEvent, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT revision,session_id,kind,operation,created_at
		FROM session_inventory_events e WHERE revision>?1 AND (operation='deleted' OR EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=e.session_id)) ORDER BY revision LIMIT 128`, after)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.SessionEvent, error) {
		var v chatdata.SessionEvent
		err := row.Scan(&v.Revision, &v.SessionID, &v.Kind, &v.Operation, common.TimeInto(&v.At))
		return v, err
	})
}

func (s *ChatStore) SideChatNeedsTitle(ctx context.Context, work workdata.Work) (bool, error) {
	var pending bool
	err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_session_settings p
		JOIN active_sessions s USING(session_id) JOIN active_work_items w ON w.work_id=p.first_work_id
		WHERE p.session_id=?1 AND p.first_work_id=?2 AND p.is_model_title_pending AND
		p.kind='side_chat' AND s.archived_at IS NULL AND w.status='completed')`, work.SessionID, work.ID).Scan(&pending)
	return pending, err
}

func (s *ChatStore) GiveSideChatModelTitle(ctx context.Context, work workdata.Work, title string) error {
	title, err := normalizeTitle(strings.Trim(title, " \n\r\t\"'“”"))
	if err != nil || utf8.RuneCountInString(title) > maxGeneratedTitle {
		return nil
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, `UPDATE session_settings AS p SET title=?3,is_model_title_pending=false
			FROM active_sessions s, active_work_items w WHERE p.session_id=?1 AND p.first_work_id=?2 AND
			p.session_id=s.session_id AND w.work_id=p.first_work_id AND w.status='completed' AND
			p.kind='side_chat' AND p.is_model_title_pending AND s.archived_at IS NULL`, work.SessionID, work.ID, title)
		if err != nil || common.Affected(tag) == 0 {
			return err
		}
		return transaction.AppendSessionEvent(ctx, tx, chatdata.Session{ID: work.SessionID, Kind: chatdata.SessionSideChat}, "titled")
	})
}
