package transaction

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

// UserDeviceTaskOrigin accepts direct user tasks and tasks created in a user chat.
const UserDeviceTaskOrigin = `(i.created_by_work_id IS NULL OR EXISTS (SELECT 1 FROM active_work_items creator
 WHERE creator.work_id=i.created_by_work_id AND creator.kind='chat'
 AND NOT coalesce(creator.metadata_json->>'scheduled',0) AND NOT coalesce(creator.metadata_json->>'backgroundSilent',0)))`

// Check the persisted owner and task provenance again at the effect boundary.
// Unattended public research, delegated jobs and app followups have no device rights.
func CheckDeviceWork(ctx context.Context, tx *common.Tx, w workdata.Work) error {
	if _, err := AssertLease(ctx, tx, w); err != nil {
		return err
	}
	if !w.UserDeviceWork() {
		return record.ErrInvalid
	}
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM active_work_items w JOIN work_executions x USING(work_id)
 JOIN active_sessions a ON a.session_id=w.session_id JOIN active_session_settings p ON p.session_id=w.session_id
 WHERE w.work_id=?1 AND w.session_id=?2 AND a.archived_at IS NULL AND p.kind IN ('chat','side_chat')
 AND w.kind=?3 AND coalesce(x.installation_id,'')=?4
 AND NOT coalesce(w.metadata_json->>'backgroundSilent',0) AND NOT coalesce(w.metadata_json->>'delegationContinuation',0)
 AND ((w.kind='chat' AND NOT coalesce(w.metadata_json->>'scheduled',0) AND x.input_message_id IS NOT NULL)
 OR (w.kind='research' AND EXISTS (
 SELECT 1 FROM job_runs r JOIN active_job_inputs i USING(job_id)
 WHERE r.request_id=w.work_id AND r.status='running' AND i.session_id=w.session_id
 AND i.kind='followup' AND NOT i.is_public_research AND i.archived_at IS NULL AND i.status<>'cancelled'
 AND i.body=?5 AND NOT EXISTS (SELECT 1 FROM active_app_followups f WHERE f.job_id=r.job_id)
 AND `+UserDeviceTaskOrigin+`
 ))))`, w.ID, w.SessionID, w.Kind, w.InstallationID, w.Text).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return record.ErrConflict
	}
	return nil
}

// IncomingFallback only fills an empty final reply. A normal reply or a
// scheduled report already carries the result, so there is no second send.
func IncomingFallback(ctx context.Context, tx *common.Tx, w workdata.Work, text string) (string, error) {
	if !w.UserDeviceWork() || strings.TrimSpace(text) != "" {
		return text, nil
	}
	var status, reason, content string
	err := tx.QueryRowContext(ctx, `SELECT status,reason,body FROM active_voice_incoming_calls
 WHERE work_id=? AND session_id=? AND status<>'ringing' ORDER BY created_at DESC LIMIT 1`, w.ID, w.SessionID).Scan(&status, &reason, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return text, nil
	}
	if err != nil {
		return "", err
	}
	switch status {
	case "answered":
		return "你已接听关于「" + reason + "」的来电。", nil
	case "declined":
		return "你拒接了来电。" + content, nil
	case "missed":
		return "电话没接通。" + content, nil
	default:
		return "电话未能送达。" + content, nil
	}
}
