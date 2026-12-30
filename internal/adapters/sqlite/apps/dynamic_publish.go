package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

func PublishDynamic(ctx context.Context, tx *common.Tx, id string, source dynamicdata.Source, definition dynamicdata.Definition,
	workID, origin sql.NullString, signature []byte) (dynamicdata.Publication, error) {
	publication := source.Describe(id)
	before, err := transaction.AppPages(ctx, tx, []string{id})
	if err != nil {
		return dynamicdata.Publication{}, err
	}
	var previous string
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT publication_id,revision FROM active_apps WHERE app_id=?1`,
		id).Scan(&previous, &revision)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		revision = 1
		_, err = tx.ExecContext(ctx, `INSERT INTO apps
			(app_id,publication_id,revision,state_json,origin_work_id,origin_session_id,origin_sha256)
			VALUES (?1,?2,?3,?4,?5,?6,?7)`, id, publication.Version, revision, common.JsonBind(source.InitialState), workID, origin, common.SHA256Bind(signature))
	case err == nil && previous != publication.Version:
		revision++
		_, err = tx.ExecContext(ctx, `UPDATE apps SET publication_id=?2,revision=?3 WHERE app_id=?1`,
			id, publication.Version, revision)
	}
	if err != nil {
		return dynamicdata.Publication{}, err
	}
	publication.Revision = revision
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_publications(app_id,publication_id,title,html,program,definition_json,published_at,action_scope)
		VALUES (?1,?2,?3,?4,?5,?6,utc_now(),?2) ON CONFLICT (app_id,publication_id) DO NOTHING`,
		id, publication.Version, source.Title, source.HTML, source.Program, common.JsonBind(definition)); err != nil {
		return dynamicdata.Publication{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT published_at FROM active_app_publications WHERE app_id=?1 AND publication_id=?2`,
		id, publication.Version).Scan(common.TimeInto(&publication.PublishedAt)); err != nil {
		return dynamicdata.Publication{}, err
	}
	publication.PublishedAt = publication.PublishedAt.UTC()
	if previous != publication.Version {
		if err := retireDynamicAppSchedules(ctx, tx, id, publication.Version); err != nil {
			return dynamicdata.Publication{}, err
		}
		if err := retireDynamicAppTasks(ctx, tx, id, publication.Version); err != nil {
			return dynamicdata.Publication{}, err
		}
		if err := appendDynamicUpdate(ctx, tx, id, publication.Version, revision, definition.Queries); err != nil {
			return dynamicdata.Publication{}, err
		}
	}
	tx.AppChanged(id, false)
	return publication, transaction.NotifyPageChange(ctx, tx, id, before[id], "dynamic")
}

func appendDynamicUpdate(ctx context.Context, tx *common.Tx, id, version string, revision int64, queries []string) error {
	body, err := json.Marshal(dynamicdata.Update{AppID: id, Version: version, Revision: revision, InvalidatedQueries: queries})
	if err != nil {
		return err
	}
	return transaction.AppendEvent(ctx, tx, id, "", "app.updated", "", "", body)
}

func retireDynamicAppTasks(ctx context.Context, tx *common.Tx, appID, version string) error {
	_, err := tx.ExecContext(ctx, `UPDATE app_tasks SET is_retired=true
		WHERE app_id=?1 AND publication_id<>?2 AND callback_revision IS NULL AND NOT is_retired`, appID, version)
	return err
}

func retireDynamicAppSchedules(ctx context.Context, tx *common.Tx, appID, version string) error {
	_, err := tx.ExecContext(ctx, `UPDATE app_schedules SET status='stale',next_run_at=NULL
		WHERE app_id=?1 AND publication_id<>?2 AND status IN ('active','paused')`, appID, version)
	return err
}
