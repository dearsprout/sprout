package transaction

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

const IdeaExecutionSelect = `SELECT x.execution_id,x.request_id,x.idea_id,x.session_id,x.mode,x.item_ids_json,
	COALESCE((SELECT session_id FROM active_sessions WHERE session_id=x.app_id),''),x.app_title,x.user_message_id,x.assistant_message_id,x.created_at,COALESCE(r.payload_json->>'status','completed')
	FROM active_idea_executions x LEFT JOIN work_records r ON r.work_id=x.execution_id AND r.domain='idea_build' `

func ScanIdeaExecution(row common.Scanner) (ideasdata.Execution, error) {
	var item ideasdata.Execution
	err := row.Scan(&item.ID, &item.RequestID, &item.IdeaID, &item.SessionID, &item.Mode, common.JsonInto(&item.ItemIDs), &item.App.ID, &item.App.Title, &item.UserMessageID, &item.AssistantMessageID, common.TimeInto(&item.CreatedAt), &item.Status)
	item.App.Kind = chatdata.SessionApp
	item.CreatedAt = item.CreatedAt.UTC()
	item.App.CreatedAt = item.CreatedAt
	item.App.UpdatedAt = item.CreatedAt
	return item, err
}

func CompleteIdea(ctx context.Context, tx *common.Tx, plan ideasdata.Plan, input ideasdata.ExecuteInput, item ideasdata.Execution, pub ideasdata.IdeaPublication) error {
	receipt, err := ideasdata.VerifyCompletion(completionReader{ctx, tx, item}, plan, input, item, pub)
	if err != nil {
		return err
	}
	if err := saveIdeaCompletion(ctx, tx, item, receipt); err != nil {
		return err
	}
	return EmitIdeaExecution(ctx, tx, item)
}

type completionReader struct {
	ctx       context.Context
	tx        *common.Tx
	execution ideasdata.Execution
}

func (r completionReader) Static() (appsdata.StaticPage, error) {
	return LoadStaticPage(r.ctx, r.tx, r.execution.App.ID, "")
}

func (r completionReader) Identity() (string, string, error) {
	ctx, tx, execution := r.ctx, r.tx, r.execution
	var title, kind string
	err := tx.QueryRowContext(ctx, `SELECT p.title,p.kind FROM active_session_settings p JOIN active_sessions s USING(session_id) WHERE p.session_id=?1 AND s.archived_at IS NULL`, execution.App.ID).Scan(&title, &kind)
	return title, kind, err
}

func (r completionReader) Markdown(plan ideasdata.Plan) (string, string, string, string, int, error) {
	ctx, tx, execution := r.ctx, r.tx, r.execution
	var path, body, artifactID, media string
	var size int
	err := tx.QueryRowContext(ctx, `SELECT r.data_json->>'path',r.data_json->>'body',a.artifact_id,a.media_type,a.content_bytes
   FROM active_session_resources r JOIN active_artifacts a ON a.session_id=r.session_id AND a.path=r.resource_id
   WHERE r.session_id=?1 AND r.kind='file' AND r.resource_id=?2 AND a.deleted_at IS NULL`, execution.App.ID, plan.FilePath).Scan(&path, &body, &artifactID, &media, &size)
	return path, body, artifactID, media, size, err
}

func (r completionReader) Dynamic(pub ideasdata.IdeaPublication) (dynamicdata.Source, dynamicdata.Definition, string, int64, bool, error) {
	ctx, tx, execution := r.ctx, r.tx, r.execution
	var actual dynamicdata.Source
	var definition dynamicdata.Definition
	var version string
	var revision int64
	var initialMatches bool
	err := tx.QueryRowContext(ctx, `SELECT a.publication_id,a.revision,a.state_json,p.title,p.html,p.program,p.definition_json,a.state_json=?2
   FROM active_apps a JOIN active_app_publications p ON p.app_id=a.app_id AND p.publication_id=a.publication_id
   WHERE a.app_id=?1`, execution.App.ID, common.JsonBind(pub.Dynamic.InitialState)).Scan(&version, &revision, common.JsonInto(&actual.InitialState), &actual.Title, &actual.HTML, &actual.Program, common.JsonInto(&definition), &initialMatches)
	return actual, definition, version, revision, initialMatches, err
}

func (r completionReader) Counts() (int, int, int, int, error) {
	ctx, tx, execution := r.ctx, r.tx, r.execution
	var files, artifacts, statics, dynamics int
	if err := tx.QueryRowContext(ctx, `SELECT
	 (SELECT count(*) FROM active_session_resources WHERE session_id=?1 AND kind='file'),
	 (SELECT count(*) FROM active_artifacts WHERE session_id=?1 AND deleted_at IS NULL),
	 (SELECT count(*) FROM active_session_resources WHERE session_id=?1 AND kind IN (?2,?3)),
	 (SELECT count(*) FROM active_apps WHERE app_id=?1)`, execution.App.ID, StaticAppVersion, StaticAppCurrent).Scan(&files, &artifacts, &statics, &dynamics); err != nil {
		return files, artifacts, statics, dynamics, err
	}
	return files, artifacts, statics, dynamics, nil
}

func (r completionReader) Message(id, role, session string) (string, error) {
	ctx, tx := r.ctx, r.tx
	var body string
	err := tx.QueryRowContext(ctx, `SELECT m.body FROM active_messages m JOIN active_session_events se USING(event_seq) WHERE m.message_id=?1 AND m.role=?2 AND se.session_id=?3`, id, role, session).Scan(&body)
	return body, err
}

func saveIdeaCompletion(ctx context.Context, tx *common.Tx, execution ideasdata.Execution, receipt ideasdata.IdeaCompletionReceipt) error {
	stored, err := ScanIdeaExecution(tx.QueryRowContext(ctx, IdeaExecutionSelect+` WHERE x.execution_id=?1`, execution.ID))
	if err != nil {
		return err
	}
	executionID := execution.ID
	actualExecution, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	expectedExecution, err := json.Marshal(execution)
	if err != nil {
		return err
	}
	if !bytes.Equal(actualExecution, expectedExecution) {
		return ideasdata.CompletionMismatch("execution receipt")
	}
	receipt.Checks = append(receipt.Checks, ideasdata.CompletionCheck{Kind: "execution", Name: executionID, Digest: ideasdata.CompletionDigest(actualExecution)})
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO idea_completion_receipts(execution_id,receipt_json) VALUES(?1,?2)`, executionID, string(raw))
	if err != nil {
		return err
	}
	var actual []byte
	if err := tx.QueryRowContext(ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, executionID).Scan(&actual); err != nil {
		return err
	}
	expected, err := ideasdata.CompletionJSON(raw)
	if err != nil {
		return err
	}
	actual, err = ideasdata.CompletionJSON(actual)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return ideasdata.CompletionMismatch("completion receipt")
	}
	return nil
}
