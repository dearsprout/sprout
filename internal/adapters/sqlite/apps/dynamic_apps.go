package apps

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type dynamicAppSnapshot struct {
	ID, Version, Program string
	Revision             int64
	State                json.RawMessage
	Definition           dynamicdata.Definition
}

const openDynamicApp = `
	FROM active_apps d
	JOIN active_session_settings p ON p.session_id=d.app_id
	JOIN active_sessions s ON s.session_id=d.app_id
	WHERE d.app_id=?1 AND p.kind='app' AND s.archived_at IS NULL`

const dynamicPublications = `
	FROM active_app_publications pub
	JOIN active_apps d ON d.app_id=pub.app_id
	JOIN active_session_settings p ON p.session_id=d.app_id
	JOIN active_sessions s ON s.session_id=d.app_id
	WHERE d.app_id=?1 AND p.kind='app' AND s.archived_at IS NULL
	AND pub.publication_id=COALESCE(NULLIF(?2,''),d.publication_id)`

func (s *AppsStore) DynamicPublication(ctx context.Context, id string) (dynamicdata.Publication, error) {
	var source dynamicdata.Source
	var definition dynamicdata.Definition
	var at time.Time
	var revision int64
	err := s.Pool.QueryRowContext(ctx, `SELECT pub.title,pub.html,pub.program,pub.definition_json,pub.published_at,d.revision`+dynamicPublications,
		id, "").Scan(&source.Title, &source.HTML, &source.Program, common.JsonInto(&definition), common.TimeInto(&at), &revision)
	if err != nil {
		return dynamicdata.Publication{}, transaction.Missing(err)
	}
	source.Capabilities = definition.Capabilities
	publication := source.Describe(id)
	publication.PublishedAt, publication.Revision = at.UTC(), revision
	return publication, nil
}

func (s *AppsStore) DynamicResource(ctx context.Context, id, version string) (string, error) {
	var body string
	err := s.Pool.QueryRowContext(ctx, `SELECT pub.html`+dynamicPublications, id, version).Scan(&body)
	return body, transaction.Missing(err)
}

func (s *AppsStore) CurrentDynamicAppDefinition(ctx context.Context, id string) (string, dynamicdata.Definition, error) {
	view, err := DynamicSnapshot(ctx, s.Pool, id)
	return view.Version, view.Definition, err
}

func DynamicSnapshot(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (dynamicAppSnapshot, error) {
	const query = `SELECT d.publication_id,d.revision,d.state_json,pub.program,pub.definition_json
		FROM active_apps d
		JOIN active_app_publications pub ON (pub.app_id,pub.publication_id)=(d.app_id,d.publication_id)
		JOIN active_session_settings p ON p.session_id=d.app_id
		JOIN active_sessions s ON s.session_id=d.app_id
		WHERE d.app_id=?1 AND p.kind='app' AND s.archived_at IS NULL`
	snapshot := dynamicAppSnapshot{ID: id}
	err := db.QueryRowContext(ctx, query, id).Scan(&snapshot.Version, &snapshot.Revision, common.JsonInto(&snapshot.State), &snapshot.Program, common.JsonInto(&snapshot.Definition))
	return snapshot, transaction.Missing(err)
}

func requireDynamicAppForegroundWork(ctx context.Context, tx *common.Tx, work workdata.Work) error {
	if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
		return err
	}
	origin, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+` WHERE w.work_id=?1 AND w.session_id=?2`, work.ID, work.SessionID))
	if err != nil {
		return transaction.Missing(err)
	}
	if origin.Kind != workdata.KindChat || origin.Scheduled {
		return recorderr.ErrInvalid
	}
	return transaction.RequireOpenSession(ctx, tx, work.SessionID)
}

func (s *AppsStore) QueryDynamicApp(ctx context.Context, id, version string, call dynamicdata.Call) (dynamicdata.Reply, error) {
	snapshot, err := DynamicSnapshot(ctx, s.Pool, id)
	if err != nil {
		return dynamicdata.Reply{}, err
	}
	if snapshot.Version != version {
		return dynamicdata.Reply{}, dynamicdata.ErrPublicationChanged
	}
	out, err := s.Rules.Programs.Evaluate(ctx, snapshot.Program, snapshot.Definition, call, snapshot.State, false, time.Now(), dynamicdata.Execution{ReadImage: func(ctx context.Context, key string) ([]byte, error) { return s.AppImage(ctx, id, key, true) }})
	if err != nil {
		return dynamicdata.Reply{}, err
	}
	return dynamicdata.Reply{Data: out.Data, Revision: snapshot.Revision}, nil
}

// The publication address tracks the exact source bytes. The action scope is
// immutable for the lifetime of a publication, including its pending calls and
// receipts. Only the caller has the arguments needed to verify their binding.
func (s *AppsStore) actionFingerprint(ctx context.Context, id, version string, call dynamicdata.Call) ([32]byte, error) {
	var scope string
	err := s.Pool.QueryRowContext(ctx, "SELECT action_scope FROM active_app_publications WHERE app_id=? AND publication_id=?", id, version).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return [32]byte{}, dynamicdata.ErrPublicationChanged
	}
	if err != nil {
		return [32]byte{}, err
	}
	return call.Fingerprint(scope)
}

func (s *AppsStore) actOnDynamicApp(ctx context.Context, id, version string, call dynamicdata.Call, callback *dynamicTaskBinding) (dynamicdata.Reply, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, dynamicdata.ActionTimeout)
	defer cancel()
	if err := call.Normalize(true); err != nil {
		return dynamicdata.Reply{}, false, err
	}
	if err := validateDynamicTaskCall(id, version, call, callback); err != nil {
		return dynamicdata.Reply{}, false, err
	}
	if err := validateDynamicAppScheduleCall(ctx, id, version, call.ID); err != nil {
		return dynamicdata.Reply{}, false, err
	}
	fingerprint, err := s.actionFingerprint(ctx, id, version, call)
	if err != nil {
		return dynamicdata.Reply{}, false, err
	}
	snapshot, err := DynamicSnapshot(ctx, s.Pool, id)
	if err != nil {
		return dynamicdata.Reply{}, false, err
	}
	reply, found, err := dynamicReceipt(ctx, s.Pool, id, call.ID, fingerprint[:])
	if err != nil || found {
		return reply, false, err
	}
	if snapshot.Version != version {
		return dynamicdata.Reply{}, false, dynamicdata.ErrPublicationChanged
	}
	if snapshot.Definition.IsTaskCallback(call.Name) != (callback != nil) {
		return dynamicdata.Reply{}, false, dynamicdata.ErrTaskForbidden
	}

	now := time.Now().UTC()
	_, scheduled := ctx.Value(DynamicScheduleClaimKey{}).(DynamicScheduleClaim)
	grant := snapshot.Definition.Grant(call.Name)
	p := progress{store: s, id: id, version: version, action: call.ID, public: grant.Public(), callback: callback}
	if len(grant.Uses) > 0 {
		if err := p.start(ctx, fingerprint[:], &now); err != nil {
			return dynamicdata.Reply{}, false, err
		}
		if s.BindCapabilities != nil {
			p.host = s.BindCapabilities(ctx)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		var invoked atomic.Int32
		operation := dynamicdata.Execution{Scheduled: scheduled, Callback: callback != nil, Invoke: func(ctx context.Context, i int, req dynamicdata.Request) (json.RawMessage, error) {
			invoked.Add(1)
			return p.invoke(ctx, i, req, attempt > 0)
		}}
		out, err := s.Rules.Programs.Evaluate(ctx, snapshot.Program, snapshot.Definition, call, snapshot.State, true, now, operation)
		if attempt > 0 && errors.Is(err, dynamicdata.ErrOperationFailed) {
			return dynamicdata.Reply{}, false, dynamicdata.ErrStateChanged
		}
		if err != nil {
			return dynamicdata.Reply{}, false, err
		}
		if callback != nil && rejectedDynamicTaskCallback(out.Data) {
			return dynamicdata.Reply{}, false, dynamicdata.ErrOperationFailed
		}
		if out.Task != nil {
			if scheduled || callback != nil || !snapshot.Definition.AllowsTask(call.Name, out.Task.ExpectsAction) {
				return dynamicdata.Reply{}, false, dynamicdata.ErrTaskForbidden
			}
			request, err := out.Task.Normalize()
			if err != nil {
				return dynamicdata.Reply{}, false, err
			}
			out.Task = &request
		}
		var created bool
		err = s.Write(ctx, func(tx *common.Tx) error {
			var currentVersion string
			var revision int64
			if err := tx.QueryRowContext(ctx, `SELECT d.publication_id,d.revision`+openDynamicApp, id).Scan(&currentVersion, &revision); err != nil {
				return transaction.Missing(err)
			}
			reply, found, err = dynamicReceipt(ctx, tx, id, call.ID, fingerprint[:])
			if err != nil || found {
				return err
			}
			if currentVersion != version {
				return dynamicdata.ErrPublicationChanged
			}
			if snapshot.Revision != revision {
				return dynamicdata.ErrStateChanged
			}
			if err := p.guard(ctx, tx); err != nil {
				return err
			}
			if len(grant.Uses) > 0 {
				// A replay must consume the entire recorded prefix, including after restart.
				var recorded int32
				if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(call_seq)+1,0) FROM active_app_calls WHERE app_id=? AND action_id=?`, id, call.ID).Scan(&recorded); err != nil {
					return err
				}
				if recorded != invoked.Load() {
					return dynamicdata.ErrStateChanged
				}
			}
			reply = dynamicdata.Reply{Data: out.Data, Revision: revision}
			if err := tx.QueryRowContext(ctx, `UPDATE apps
			SET state_json=?2, revision=revision+CASE WHEN state_json=?2 THEN 0 ELSE 1 END
			WHERE app_id=?1 RETURNING revision`, id, common.JsonBind(out.State)).Scan(&reply.Revision); err != nil {
				return err
			}
			if out.Task != nil {
				// The return action owns the data change. Admission may leave the old state intact.
				if reply.Revision != revision {
					return dynamicdata.ErrTaskForbidden
				}
				reply.Task, err = admitDynamicAppTask(ctx, tx, id, version, call, *out.Task)
				if err != nil {
					return err
				}
			}
			if reply.Revision != revision {
				tx.AppChanged(id, true)
				reply.InvalidatedQueries = out.InvalidatedQueries
				if err := appendDynamicUpdate(ctx, tx, id, version, reply.Revision, reply.InvalidatedQueries); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO app_receipts(app_id, action_id, publication_id, action_sha256, reply_json)
			VALUES (?1,?2,?3,?4,?5)`, id, call.ID, version, common.SHA256Bind(fingerprint[:]), common.JsonBind(reply))
			if err != nil {
				return err
			}
			if callback != nil {
				if err := finishDynamicTaskCallback(ctx, tx, *callback, reply.Revision); err != nil {
					return err
				}
			}
			if len(grant.Uses) > 0 {
				if _, err := tx.ExecContext(ctx, `DELETE FROM app_actions WHERE app_id=? AND action_id=?`, id, call.ID); err != nil {
					return err
				}
			}
			created = true
			return nil
		})
		if !errors.Is(err, dynamicdata.ErrStateChanged) {
			return reply, created, err
		}
		if attempt > 0 {
			break
		}
		snapshot, err = DynamicSnapshot(ctx, s.Pool, id)
		if err != nil {
			return dynamicdata.Reply{}, false, err
		}
		if snapshot.Version != version {
			return dynamicdata.Reply{}, false, dynamicdata.ErrPublicationChanged
		}
	}
	return dynamicdata.Reply{}, false, dynamicdata.ErrStateChanged
}

func dynamicReceipt(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id, actionID string, fingerprint []byte) (dynamicdata.Reply, bool, error) {
	var previous []byte
	var reply dynamicdata.Reply
	err := db.QueryRowContext(ctx, `SELECT unhex(action_sha256),reply_json FROM active_app_receipts WHERE app_id=?1 AND action_id=?2`,
		id, actionID).Scan(&previous, common.JsonInto(&reply))
	if errors.Is(err, sql.ErrNoRows) {
		return reply, false, nil
	}
	if err != nil {
		return reply, false, err
	}
	if !bytes.Equal(fingerprint, previous) {
		return dynamicdata.Reply{}, false, dynamicdata.ErrActionIDConflict
	}
	return reply, true, nil
}
