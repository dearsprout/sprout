package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
)

const dynamicTaskCallbackPrefix = "app_task_callback_"

type dynamicTaskBinding struct {
	work                               workdata.Work
	appID, version, action, callbackID string
	agentID, message                   string
}

type dynamicTaskQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func admitDynamicAppTask(ctx context.Context, tx *common.Tx, id, version string, call dynamicdata.Call, request dynamicdata.TaskRequest) (*dynamicdata.TaskHandle, error) {
	task := &dynamicdata.TaskHandle{TaskID: request.ID}
	task.AgentID = "work:" + task.TaskID
	// Sprout's task input has a durable mailbox submission, without a chat transcript message.
	task.MessageID = task.TaskID
	var work workdata.Work
	if err := transaction.Submit(ctx, tx, workdata.Submission{
		ID: task.TaskID, SessionID: id, Kind: dynamicdata.TaskWorkKind, Text: request.Message,
	}, &work); err != nil {
		return nil, err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO app_tasks
		(work_id,app_id,publication_id,origin_action_name,origin_action_id,expected_action_name,callback_action_id,expires_at)
		VALUES(?1,?2,?3,?4,?5,?6,?7,(strftime('%Y-%m-%d %H:%M:%f', 'now', '+15 minutes') || '000000+00:00'))`,
		task.TaskID, id, version, call.Name, call.ID, request.ExpectsAction,
		dynamicTaskCallbackPrefix+recorderr.NewID())
	if err != nil {
		return nil, err
	}
	return task, nil
}

func (s *AppsStore) DynamicAppTaskStatus(ctx context.Context, appID, version, taskID string) (dynamicdata.TaskStatus, error) {
	status := dynamicdata.TaskStatus{TaskHandle: dynamicdata.TaskHandle{TaskID: taskID}}
	var workState string
	err := s.Pool.QueryRowContext(ctx, `SELECT w.agent_id,w.work_id,w.status,t.expected_action_name,t.callback_revision,COALESCE(w.terminal_reason,'')
		FROM active_app_tasks t JOIN active_work_items w ON w.work_id=t.work_id
		JOIN active_sessions a ON a.session_id=t.app_id AND a.archived_at IS NULL
		JOIN active_session_settings p ON p.session_id=t.app_id AND p.kind='app'
		WHERE t.app_id=?1 AND t.publication_id=?2 AND t.work_id=?3`, appID, version, taskID).
		Scan(&status.AgentID, &status.MessageID, &workState, &status.ExpectedAction, &status.Revision, &status.FailureReason)
	if err != nil {
		return dynamicdata.TaskStatus{}, transaction.Missing(err)
	}
	switch workState {
	case "queued", "running":
		status.Status, status.ReturnContractStatus = workState, "pending"
	case "completed":
		if status.Revision == nil {
			status.Status, status.ReturnContractStatus, status.FailureReason = "failed", "unsatisfied", "app_task_callback_missing"
			break
		}
		status.Status, status.ReturnContractStatus, status.CompletedAction = "completed", "satisfied", status.ExpectedAction
	default:
		status.Status, status.ReturnContractStatus = "failed", "unsatisfied"
		if status.FailureReason == "" {
			status.FailureReason = "app_task_stopped"
		}
	}
	return status, nil
}

func readDynamicTaskBinding(ctx context.Context, db dynamicTaskQuery, work workdata.Work) (dynamicTaskBinding, error) {
	binding := dynamicTaskBinding{work: work}
	err := db.QueryRowContext(ctx, `SELECT t.app_id,t.publication_id,t.expected_action_name,t.callback_action_id,w.agent_id,w.metadata_json->>'text'
		FROM active_app_tasks t JOIN active_work_items w ON w.work_id=t.work_id
		JOIN work_executions x ON x.work_id=w.work_id
		WHERE t.work_id=?1 AND t.app_id=?2 AND w.session_id=?2 AND w.kind='app_task'
			AND w.status='running' AND w.lease_owner_id=?3 AND x.generation=?4 AND x.lease_expires_at>utc_now()`,
		work.ID, work.SessionID, work.Owner, work.Generation).
		Scan(&binding.appID, &binding.version, &binding.action, &binding.callbackID, &binding.agentID, &binding.message)
	if errors.Is(err, sql.ErrNoRows) {
		return dynamicTaskBinding{}, job.ErrLease
	}
	return binding, err
}

func checkDynamicTaskVersion(ctx context.Context, db dynamicTaskQuery, binding dynamicTaskBinding) error {
	var current string
	var active, retired bool
	err := db.QueryRowContext(ctx, `SELECT d.publication_id,t.expires_at>utc_now(),t.is_retired
		FROM active_app_tasks t
		JOIN active_apps d ON d.app_id=t.app_id
		JOIN active_sessions a ON a.session_id=t.app_id AND a.archived_at IS NULL
		JOIN active_session_settings p ON p.session_id=t.app_id AND p.kind='app'
		WHERE t.work_id=?1 AND t.app_id=?2`, binding.work.ID, binding.appID).Scan(&current, &active, &retired)
	if err != nil {
		return transaction.Missing(err)
	}
	if retired || current != binding.version {
		return dynamicdata.ErrPublicationChanged
	}
	if !active {
		return dynamicdata.ErrTaskExpired
	}
	return nil
}

func (s *AppsStore) DynamicAppTaskMessage(ctx context.Context, work workdata.Work) (string, error) {
	binding, err := readDynamicTaskBinding(ctx, s.Pool, work)
	if err != nil {
		return "", err
	}
	if err := checkDynamicTaskVersion(ctx, s.Pool, binding); err != nil {
		return "", err
	}
	return binding.message, nil
}

func (s *AppsStore) CompleteDynamicAppTask(ctx context.Context, work workdata.Work, args json.RawMessage) error {
	binding, err := readDynamicTaskBinding(ctx, s.Pool, work)
	if err != nil {
		return err
	}
	if err := checkDynamicTaskVersion(ctx, s.Pool, binding); err != nil {
		return err
	}
	call := dynamicdata.Call{Name: binding.action, ID: binding.callbackID, Args: args}
	_, _, err = s.actOnDynamicApp(ctx, binding.appID, binding.version, call, &binding)
	return err
}

func validateDynamicTaskCall(id, version string, call dynamicdata.Call, binding *dynamicTaskBinding) error {
	if binding == nil {
		if strings.HasPrefix(call.ID, dynamicTaskCallbackPrefix) {
			return dynamicdata.ErrTaskForbidden
		}
		return nil
	}
	if id != binding.appID || version != binding.version || call.Name != binding.action || call.ID != binding.callbackID {
		return dynamicdata.ErrTaskForbidden
	}
	return nil
}

func rejectedDynamicTaskCallback(data json.RawMessage) bool {
	var result struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(data, &result) == nil && strings.TrimSpace(result.Error) != ""
}

func guardDynamicTaskCallback(ctx context.Context, tx *common.Tx, binding dynamicTaskBinding) error {
	authority, err := readDynamicTaskBinding(ctx, tx, binding.work)
	if err != nil {
		return err
	}
	if authority.appID != binding.appID || authority.version != binding.version ||
		authority.action != binding.action || authority.callbackID != binding.callbackID {
		return dynamicdata.ErrTaskForbidden
	}
	return checkDynamicTaskVersion(ctx, tx, authority)
}

func finishDynamicTaskCallback(ctx context.Context, tx *common.Tx, binding dynamicTaskBinding, revision int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE app_tasks SET callback_revision=?2 WHERE work_id=?1`,
		binding.work.ID, revision); err != nil {
		return err
	}
	if err := transaction.Terminalize(ctx, tx, binding.work.ID, binding.agentID, "completed", "", ""); err != nil {
		return err
	}
	return transaction.AppendEvent(ctx, tx, binding.appID, binding.work.ID, "work.completed", "", "", nil)
}

func (s *AppsStore) FailDynamicAppTask(ctx context.Context, work workdata.Work, code string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		binding, err := readDynamicTaskBinding(ctx, tx, work)
		if err != nil {
			return err
		}
		if err := transaction.Terminalize(ctx, tx, work.ID, binding.agentID, "failed", "", code); err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, binding.appID, work.ID, "work.failed", "", "", nil)
	})
}
