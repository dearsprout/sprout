package ideas

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *IdeasStore) HasExecution(ctx context.Context, request string) (bool, error) {
	var exists bool
	if err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_idea_executions WHERE request_id=?1)`, request).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func (s *IdeasStore) ActivationSources(ctx context.Context, ideaID, session string) (string, []proactivitydata.ConnectorSource, []proactivitydata.PublicSource, bool, error) {
	var sources []proactivitydata.ConnectorSource
	var public []proactivitydata.PublicSource
	var owner string
	err := s.Pool.QueryRowContext(ctx, `SELECT i.owner_session_id,i.connector_sources_json,i.public_sources_json`+ownedIdeaFrom+` AND i.idea_id=?1 AND EXISTS(SELECT 1 FROM active_session_settings ip JOIN active_sessions a USING(session_id) WHERE ip.session_id=?2 AND a.archived_at IS NULL AND (ip.is_primary OR ip.kind='side_chat'))`, ideaID, session).Scan(&owner, common.JsonInto(&sources), common.JsonInto(&public))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil, false, err
	}
	return owner, sources, public, err == nil, nil
}

func (s *IdeasStore) CommitExecution(ctx context.Context, ideaID string, input ideasdata.ExecuteInput) (ideasdata.Execution, error) {
	var item ideasdata.Execution
	err := s.Write(ctx, func(tx *common.Tx) error {
		existing, err := transaction.ScanIdeaExecution(tx.QueryRowContext(ctx, transaction.IdeaExecutionSelect+` WHERE x.request_id=?1`, input.RequestID))
		if err == nil {
			if existing.IdeaID != ideaID || existing.SessionID != input.SessionID ||
				existing.Mode != input.Mode || !slices.Equal(existing.ItemIDs, input.ItemIDs) {
				return recorderr.ErrConflict
			}
			item = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		plan, err := buildOwnedIdea(ctx, tx, ideaID, input)
		if err != nil {
			return err
		}
		var at time.Time
		var recent bool
		if err := tx.QueryRowContext(ctx, `SELECT utc_now(), EXISTS(
			SELECT 1 FROM active_idea_executions x LEFT JOIN work_records r ON r.work_id=x.execution_id AND r.domain='idea_build'
            WHERE x.session_id=?1 AND x.idea_id=?2 AND (r.payload_json->>'status' IN ('building','needs_user_input') OR
            (COALESCE(r.payload_json->>'status','completed')='completed' AND x.created_at > (strftime('%Y-%m-%d %H:%M:%f', 'now', '-2 minutes') || '000000+00:00')))
			) FROM active_sessions s JOIN active_session_settings p USING(session_id)
			WHERE s.session_id=?1 AND s.archived_at IS NULL`, input.SessionID, ideaID).Scan(common.TimeInto(&at), &recent); err != nil {
			return transaction.Missing(err)
		}
		if recent {
			return ideasdata.ErrRecentExecution
		}
		if plan.Brief != nil {
			item, err = transaction.StartIdeaBuild(ctx, tx, plan, input, at.UTC())
		} else {
			item, err = buildIdeaApp(ctx, tx, plan, input, at.UTC())
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO idea_executions
			(execution_id,request_id,idea_id,session_id,mode,item_ids_json,app_id,app_title,user_message_id,assistant_message_id,created_at)
			VALUES(?1,?2,?3,?4,?5,COALESCE(?6,'{}'),NULLIF(?7,''),?8,?9,?10,?11)`,
			item.ID, item.RequestID, item.IdeaID, item.SessionID, item.Mode, common.JsonArray(item.ItemIDs), item.App.ID, item.App.Title, item.UserMessageID, item.AssistantMessageID, common.TimeBind(item.CreatedAt))
		if err != nil {
			return err
		}
		if plan.Brief != nil {
			return transaction.EmitIdeaExecution(ctx, tx, item)
		}
		return transaction.CompleteIdea(ctx, tx, plan, input, item, ideasdata.IdeaPublication{})
	})
	if err != nil {
		return ideasdata.Execution{}, err
	}
	return item, nil
}

func buildIdeaApp(ctx context.Context, tx *common.Tx, plan ideasdata.Plan, input ideasdata.ExecuteInput, at time.Time) (ideasdata.Execution, error) {
	app, created, err := transaction.CreateSession(ctx, tx, chatdata.SessionInput{ID: recorderr.NewID(), Title: plan.Idea.Title, Kind: chatdata.SessionApp})
	if err != nil {
		return ideasdata.Execution{}, err
	}
	if !created {
		return ideasdata.Execution{}, recorderr.ErrConflict
	}
	appID := app.ID
	if plan.Idea.Icon != "" {
		if err := transaction.PublishAppIcon(ctx, tx, appID, plan.Idea.Icon, false); err != nil {
			return ideasdata.Execution{}, err
		}
	}
	if err := transaction.AppendSessionEvent(ctx, tx, app, "created"); err != nil {
		return ideasdata.Execution{}, err
	}
	if plan.FilePath != "" {
		if err := transaction.WriteWorkspaceText(ctx, tx, appID, plan.FilePath, plan.FileBody, at); err != nil {
			return ideasdata.Execution{}, err
		}
		artifactID := recorderr.NewID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(session_id,artifact_id,path,media_type,content_bytes,modified_at)
		VALUES(?1,?2,?3,'text/markdown',?4,?5)`, appID, artifactID, plan.FilePath, len(plan.FileBody), common.TimeBind(at)); err != nil {
			return ideasdata.Execution{}, err
		}
		if err := transaction.PublishArtifact(ctx, tx, appID, "", artifactID, "created"); err != nil {
			return ideasdata.Execution{}, err
		}
	}
	user, err := transaction.AppendCardMessage(ctx, tx, input.SessionID, "", chatdata.Message{
		Role: "user", Text: "立即开始！", CreatedAt: at, Cards: []chatdata.Card{
			{Kind: "idea", ID: plan.Idea.ID, Title: plan.Idea.Title, Summary: plan.Idea.Summary, IdeaReference: &chatdata.IdeaReference{SelectedItemIDs: plan.SelectedItemIDs}},
		},
	})
	if err != nil {
		return ideasdata.Execution{}, err
	}
	answer := "应用已创建。已准备的内容保存在《" + plan.FilePath + "》，可以打开继续编辑。"
	assistant, err := transaction.AppendCardMessage(ctx, tx, input.SessionID, "", chatdata.Message{
		Role: "assistant", Text: answer, CreatedAt: at,
		Cards: []chatdata.Card{{Kind: "app", ID: appID, Title: plan.Idea.Title}},
	})
	if err != nil {
		return ideasdata.Execution{}, err
	}
	return ideasdata.Execution{
		ID: recorderr.NewID(), RequestID: input.RequestID, IdeaID: plan.Idea.ID, SessionID: input.SessionID,
		Status: ideasdata.Completed, Mode: input.Mode, ItemIDs: input.ItemIDs,
		App:           chatdata.Session{ID: appID, Title: plan.Idea.Title, Kind: chatdata.SessionApp, CreatedAt: at, UpdatedAt: at},
		UserMessageID: user, AssistantMessageID: assistant, CreatedAt: at,
	}, nil
}
