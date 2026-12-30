package work

import (
	browserstore "github.com/dearsprout/sprout/internal/adapters/sqlite/browser"

	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// SendDelegatedInput is a parent's private follow-up, not a user chat message.
func (s *WorkStore) SendDelegatedInput(ctx context.Context, parent workdata.Work, id, requestID, text string, policy delegationdata.InputPolicy) (workdata.Work, error) {
	return s.sendDelegatedInput(ctx, parent, id, requestID, text, "", policy)
}

// SendBrowserInput binds a private update to the currently executing window.
// It cannot take over a user-controlled window or create a second child.
func (s *WorkStore) SendBrowserInput(ctx context.Context, parent workdata.Work, windowID, requestID, text string, policy delegationdata.InputPolicy) (workdata.Work, error) {
	return s.sendDelegatedInput(ctx, parent, "", requestID, text, windowID, policy)
}

func (s *WorkStore) sendDelegatedInput(ctx context.Context, parent workdata.Work, id, requestID, text, windowID string, policy delegationdata.InputPolicy) (workdata.Work, error) {
	if policy.Authorize == nil || policy.Prepare == nil || requestID == "" || strings.TrimSpace(text) == "" || len(text) > 200000 || !utf8.ValidString(text) {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	var child workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error {
		saved, owner, err := transaction.LeasedDelegationWork(ctx, tx, parent)
		if err != nil {
			return err
		}
		if windowID != "" {
			if err := tx.QueryRowContext(ctx, "SELECT work_id FROM active_browser_runs WHERE session_id=?1 AND browser_run_id=?2", parent.SessionID, windowID).Scan(&id); err != nil {
				return transaction.Missing(err)
			}
		}
		if windowID == "" {
			if owner != saved.AgentID() {
				return recorderr.ErrInvalid
			}
			var found bool
			child, found, err = recoverSend(ctx, tx, saved, requestID, id, text, policy.Authorize)
			if err != nil || found {
				return err
			}
			child, err = latestDelegation(ctx, tx, parent.SessionID, id)
			if err == nil {
				id = child.ID
			}
		} else {
			child, err = transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.session_id=?1 AND w.work_id=?2", parent.SessionID, id))
		}
		if err != nil {
			return transaction.Missing(err)
		}
		if err := policy.Authorize(saved, child); err != nil {
			return err
		}

		var previousWork, previousText string
		err = tx.QueryRowContext(ctx, "SELECT work_id,text FROM work_inputs WHERE request_id=?1", requestID).Scan(&previousWork, &previousText)
		if err == nil {
			if windowID == "" || previousWork != id || previousText != text {
				return recorderr.ErrConflict
			}
			if windowID != "" {
				var binding string
				err = tx.QueryRowContext(ctx, `SELECT value FROM active_work_items w,json_each(w.metadata_json,'$.browserInputWindows') WHERE w.work_id=?1 AND key=?2`, id, requestID).Scan(&binding)
				if err != nil || binding != windowID {
					return recorderr.ErrConflict
				}
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if windowID != "" {
			if err := (&browserstore.BrowserStore{DB: s.DB}).CheckBrowserInputCheckpoint(child); err != nil {
				return err
			}
			var active bool
			if err := tx.QueryRowContext(ctx, `SELECT controller='assistant' AND runtime_kind='cloud' AND status IN ('ready','waiting_for_user') AND expires_at>utc_now() FROM active_browser_runs WHERE session_id=?1 AND browser_run_id=?2 AND work_id=?3`, parent.SessionID, windowID, id).Scan(&active); err != nil {
				return transaction.Missing(err)
			}
			if !active {
				return recorderr.ErrConflict
			}
		}
		if windowID == "" {
			if child.DelegationRole == workdata.DelegationAppBuilder {
				if err := checkBuilderInput(ctx, tx, saved, child); err != nil {
					return err
				}
			}
			switch child.State {
			case "completed", "failed", "cancelled", "interrupted":
				if policy.Resume == nil {
					return recorderr.ErrConflict
				}
				in, err := policy.Resume(saved, &child)
				if err != nil {
					return err
				}
				if in.ID != requestID || in.PreviousRunID != child.ID || in.DelegationTaskID != child.TaskID() || in.ParentID != saved.ID || in.DelegationRecipientID != saved.ID || in.SessionID != saved.SessionID || in.DelegationRole != child.DelegationRole {
					return recorderr.ErrInvalid
				}
				if child.DelegationRole == workdata.DelegationAppBuilder {
					if err := resumeBuilder(ctx, tx, child, in); err != nil {
						return err
					}
					child = workdata.Work{Submission: in}
					return nil
				}
				return transaction.Submit(ctx, tx, in, &child)
			}
		}
		if child.State != "queued" && child.State != "running" {
			return recorderr.ErrConflict
		}
		var taken bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM work_items WHERE work_id=?1)", requestID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return recorderr.ErrConflict
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO work_inputs(request_id,work_id,text,sender_work_id) VALUES(?1,?2,?3,?4)", requestID, id, text, saved.ID); err != nil {
			return err
		}
		if windowID != "" {
			// Store the immutable window binding beside the work metadata so
			// crash recovery does not depend on the window's current owner.
			binding, err := json.Marshal(map[string]string{requestID: windowID})
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_set(metadata_json,'$.browserInputWindows',json_patch(COALESCE(json_extract(metadata_json,'$.browserInputWindows'),'{}'),json(?2))) WHERE work_id=?1`, id, string(binding)); err != nil {
				return err
			}
		}

		sources, err := policy.Prepare(saved, child)
		if err != nil {
			return err
		}
		if err := appendDelegatedSources(ctx, tx, child, sources); err != nil {
			return err
		}

		if err := transaction.RevokeMatchingApprovals(ctx, tx, id, "", true); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE work_items SET status='queued',phase='admission',updated_at=utc_now() WHERE work_id=?1 AND phase=?2 AND status='running' AND lease_owner_id IS NULL`, id, transaction.ProcessWaitPhase)
		return err
	})
	return child, err
}

func (s *WorkStore) RecoverDelegatedInput(ctx context.Context, parent workdata.Work, requestID, childID, text string, owns delegationdata.Ownership) (workdata.Work, bool, error) {
	return recoverSend(ctx, s.Pool, parent, requestID, childID, text, owns)
}

func latestDelegation(ctx context.Context, db common.RunReader, session, id string) (workdata.Work, error) {
	return ReadWork(db.QueryRowContext(ctx, transaction.WorkSelect+` WHERE w.session_id=?1 AND w.kind='subagent'
 AND coalesce(w.metadata_json->>'delegationTaskId',w.work_id)=?2 ORDER BY w.rowid DESC LIMIT 1`, session, id))
}

func recoverSend(ctx context.Context, db common.RunReader, parent workdata.Work, requestID, childID, text string, owns delegationdata.Ownership) (workdata.Work, bool, error) {
	child, err := ReadWork(db.QueryRowContext(ctx, transaction.WorkSelect+`
 LEFT JOIN work_inputs i ON i.request_id=?2 AND i.work_id=w.work_id
 WHERE w.session_id=?1 AND w.kind='subagent' AND
 ((w.work_id=?2 AND w.metadata_json->>'previousRunId' IS NOT NULL AND w.metadata_json->>'delegationRecipientId'=?3)
 OR (i.request_id IS NOT NULL AND i.sender_work_id=?3))`, parent.SessionID, requestID, parent.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return workdata.Work{}, false, nil
	}
	if err != nil {
		return workdata.Work{}, false, err
	}
	if owns == nil {
		return workdata.Work{}, false, recorderr.ErrInvalid
	}
	if err := owns(parent, child); err != nil {
		return workdata.Work{}, false, err
	}
	accepted := child.Text
	if child.ID != requestID {
		if err := db.QueryRowContext(ctx, "SELECT text FROM work_inputs WHERE request_id=?1 AND work_id=?2", requestID, child.ID).Scan(&accepted); err != nil {
			return workdata.Work{}, false, err
		}
	}
	if child.TaskID() != childID || accepted != text {
		return workdata.Work{}, false, recorderr.ErrConflict
	}
	child.Result, child.Error = "", ""
	return child, true, nil
}

func appendDelegatedSources(ctx context.Context, tx *common.Tx, work workdata.Work, sources []string) error {
	if work.DelegationRecipientID == "" {
		return nil
	}
	var saved []string
	if work.InheritedSources != "" {
		if err := json.Unmarshal([]byte(work.InheritedSources), &saved); err != nil {
			return err
		}
	}
	saved = append(saved, sources...)
	slices.Sort(saved)
	raw, err := json.Marshal(slices.Compact(saved))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE work_items SET metadata_json=json_set(metadata_json,'$.inheritedSources',?2) WHERE work_id=?1", work.ID, string(raw))
	return err
}

func (s *WorkStore) RecoverBrowserInput(ctx context.Context, parent workdata.Work, requestID, windowID, text string, owns delegationdata.Ownership) (workdata.Work, bool, error) {
	var id, accepted, bindings string
	err := s.Pool.QueryRowContext(ctx, `SELECT i.work_id,i.text,COALESCE(json_extract(w.metadata_json,'$.browserInputWindows'),'{}') FROM work_inputs i JOIN active_work_items w USING(work_id) WHERE w.session_id=?1 AND i.request_id=?2`, parent.SessionID, requestID).Scan(&id, &accepted, &bindings)
	if errors.Is(err, sql.ErrNoRows) {
		return workdata.Work{}, false, nil
	}
	if err != nil {
		return workdata.Work{}, false, err
	}
	var windows map[string]string
	if err = json.Unmarshal([]byte(bindings), &windows); err != nil {
		return workdata.Work{}, false, err
	}
	if accepted != text || windows[requestID] != windowID {
		return workdata.Work{}, false, recorderr.ErrConflict
	}
	child, err := s.WorkByID(ctx, parent.SessionID, id)
	if err != nil {
		return workdata.Work{}, false, err
	}
	if owns == nil {
		return workdata.Work{}, false, recorderr.ErrInvalid
	}
	if err := owns(parent, child); err != nil {
		return workdata.Work{}, false, err
	}
	child.Result, child.Error = "", ""
	return child, true, nil
}
