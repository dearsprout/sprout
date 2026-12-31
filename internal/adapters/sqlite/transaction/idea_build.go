package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

// The first builder work ID owns the execution, even across a clarification.
// Keep the selected scope private. Only the active work can change its outcome.
type ideaBuild struct {
	Status   string                `json:"status"`
	WorkID   string                `json:"workId"`
	Selected []string              `json:"selected"`
	Review   *ideasdata.Assessment `json:"review,omitempty"`
}

const ideaDomain = "idea_build"

// StartIdeaBuild records a confirmed chat turn and its acknowledgement without
// another model turn. Its private child uses the normal delegation policy,
// scheduler, snapshot and continuation, all admitted in the caller's write.
func StartIdeaBuild(ctx context.Context, tx *common.Tx, plan ideasdata.Plan, input ideasdata.ExecuteInput, at time.Time) (ideasdata.Execution, error) {
	id := record.NewID()
	item := ideasdata.Execution{ID: id, RequestID: input.RequestID, IdeaID: plan.Idea.ID, SessionID: input.SessionID, Mode: input.Mode, ItemIDs: input.ItemIDs, Status: ideasdata.Building, CreatedAt: at,
		App: chatdata.Session{Title: plan.Idea.Title, Kind: chatdata.SessionApp, CreatedAt: at, UpdatedAt: at}, AssistantMessageID: record.NewID()}
	var parent workdata.Work
	ref := chatdata.Card{Kind: "idea", ID: item.IdeaID, Title: item.App.Title, Summary: plan.Idea.Summary, IdeaReference: &chatdata.IdeaReference{SelectedItemIDs: plan.SelectedItemIDs}}
	turn := workdata.Submission{ID: record.NewID(), SessionID: item.SessionID, Kind: workdata.KindChat, Text: plan.Brief.Request}
	if err := submit(ctx, tx, turn, &parent, &ref); err != nil {
		return item, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT input_message_id FROM work_executions WHERE work_id=?1", parent.ID).Scan(&item.UserMessageID); err != nil {
		return item, err
	}
	in, err := tx.Rules.Delegation.PrepareChild(parent, workdata.Submission{ID: id, SessionID: item.SessionID, Kind: workdata.KindSubagent, ParentID: parent.ID, Text: plan.Brief.Request, DelegationTitle: plan.Brief.Title, DelegationRole: workdata.DelegationAppBuilder}, nil)
	if err != nil {
		return item, err
	}
	if err := AdmitAppBuilder(ctx, tx, in, appsdata.Build{ID: id, Brief: *plan.Brief, FromIdea: true, IdeaIcon: plan.Idea.Icon}); err != nil {
		return item, err
	}
	if err := StoreDomain(ctx, tx, id, ideaDomain, ideaBuild{Status: item.Status, WorkID: id, Selected: plan.SelectedItemIDs, Review: plan.Review}); err != nil {
		return item, err
	}
	const ack = "已开始搭建，完成后会把应用发到这里。"
	if err := Terminalize(ctx, tx, parent.ID, "root:"+item.SessionID, "completed", ack, ""); err != nil {
		return item, err
	}
	if err := AppendEventAt(ctx, tx, item.SessionID, parent.ID, "message.created", ack, "assistant", nil, item.AssistantMessageID, time.Now()); err != nil {
		return item, err
	}
	return item, AppendEvent(ctx, tx, item.SessionID, parent.ID, "work.completed", "", "", nil)
}

func AdmitAppBuilder(ctx context.Context, tx *common.Tx, in workdata.Submission, b appsdata.Build) error {
	var child workdata.Work
	if err := Submit(ctx, tx, in, &child); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json) VALUES(?1,?2,?3)`, in.ID, workdata.DelegationAppBuilder, common.JsonBind(b)); err != nil {
		return err
	}
	if !b.FromIdea || b.ID == in.ID {
		return nil
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT payload_json->>'status' FROM work_records WHERE work_id=?1 AND domain=?2`, b.ID, ideaDomain).Scan(&status); err != nil {
		return err
	}
	if status != ideasdata.NeedsUserInput && status != ideasdata.Failed {
		return record.ErrConflict
	}
	return updateIdeaBuild(ctx, tx, b.ID, in.SessionID, in.PreviousRunID, status, in.ID, ideasdata.Building)
}

func EmitIdeaExecution(ctx context.Context, tx *common.Tx, item ideasdata.Execution) error {
	raw, err := json.Marshal(struct {
		ideasdata.Execution
		State string `json:"state"`
	}{item, item.Status})
	if err != nil {
		return err
	}
	return AppendEvent(ctx, tx, item.SessionID, "", "idea.updated", "", "", raw)
}

// Failure, cancellation and a completed question never publish a placeholder.
// A committed publication wins even if the worker then loses its lease.
func settleIdeaBuild(ctx context.Context, tx *common.Tx, id, state string) error {
	var root, session string
	var question bool
	err := tx.QueryRowContext(ctx, `SELECT b.payload_json->>'id',w.session_id,b.payload_json->>'question' IS NOT NULL AND b.payload_json->>'answer' IS NULL
        FROM work_records b JOIN active_work_items w USING(work_id)
        WHERE b.work_id=?1 AND b.domain=?2 AND b.payload_json->>'fromIdea'=1 AND b.payload_json->>'published' IS NULL`, id, workdata.DelegationAppBuilder).Scan(&root, &session, &question)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	status := ideasdata.Failed
	if state == "completed" && question {
		status = ideasdata.NeedsUserInput
	}
	return updateIdeaBuild(ctx, tx, root, session, id, ideasdata.Building, id, status)
}

func updateIdeaBuild(ctx context.Context, tx *common.Tx, id, session, previous, from, workID, status string) error {
	result, err := tx.ExecContext(ctx, `UPDATE work_records SET payload_json=json_set(payload_json,'$.status',?1,'$.workId',?2)
        WHERE work_id=?3 AND domain=?4 AND payload_json->>'workId'=?5 AND payload_json->>'status'=?6`, status, workID, id, ideaDomain, previous, from)
	if err != nil {
		return err
	}
	if common.Affected(result) != 1 {
		return record.ErrConflict
	}
	item, err := ScanIdeaExecution(tx.QueryRowContext(ctx, IdeaExecutionSelect+" WHERE x.execution_id=?1 AND x.session_id=?2", id, session))
	if err != nil {
		return err
	}
	return EmitIdeaExecution(ctx, tx, item)
}

func CompleteIdeaBuild(ctx context.Context, tx *common.Tx, w workdata.Work, b appsdata.Build, source dynamicdata.Source, def dynamicdata.Definition, page appsdata.StaticPage) error {
	var state ideaBuild
	if err := tx.QueryRowContext(ctx, `SELECT payload_json FROM work_records WHERE work_id=?1 AND domain=?2`, b.ID, ideaDomain).Scan(common.JsonInto(&state)); err != nil {
		return err
	}
	if state.WorkID != w.ID || state.Status != ideasdata.Building || b.Published != b.ID {
		return record.ErrConflict
	}
	state.Status = ideasdata.Completed
	if err := StoreDomain(ctx, tx, b.ID, ideaDomain, state); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE idea_executions SET app_id=?1 WHERE execution_id=?1 AND session_id=?2 AND app_id IS NULL AND app_title=?3`, b.ID, w.SessionID, source.Title)
	if err != nil {
		return err
	}
	if common.Affected(result) != 1 {
		return record.ErrConflict
	}
	item, err := ScanIdeaExecution(tx.QueryRowContext(ctx, IdeaExecutionSelect+" WHERE x.execution_id=?1", b.ID))
	if err != nil {
		return err
	}
	plan := ideasdata.Plan{Idea: ideasdata.Summary{Title: source.Title}, SelectedItemIDs: state.Selected, Review: state.Review}
	input := ideasdata.ExecuteInput{SessionID: item.SessionID, Mode: item.Mode, ItemIDs: item.ItemIDs}
	pub := ideasdata.IdeaPublication{AuditDigest: b.AuditDigest}
	if b.Brief.Kind == "static" {
		pub.Static = &page
	} else {
		pub.Dynamic = &source
		pub.Definition = &def
	}
	return CompleteIdea(ctx, tx, plan, input, item, pub)
}
