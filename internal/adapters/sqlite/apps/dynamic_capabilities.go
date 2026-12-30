package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	d "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (s *AppsStore) TickDynamicCapabilities(ctx context.Context, now time.Time) error {
	claim, err := s.ClaimDynamicSchedule(ctx, now, true)
	if err != nil || claim.CallID == "" {
		return err
	}
	return s.RunDynamicAppSchedule(ctx, claim)
}

type actionFlight struct {
	fingerprint [32]byte
	done        chan struct{}
	reply       d.Reply
	created     bool
	err         error
}

// Browser disconnects release the HTTP waiter, not the operation. Scheduled
// runs and task callbacks retain their owner's cancellation and lease.
func (s *AppsStore) ActOnDynamicApp(ctx context.Context, id, version string, call d.Call) (d.Reply, bool, error) {
	if err := call.Normalize(true); err != nil {
		return d.Reply{}, false, err
	}
	if err := validateDynamicAppScheduleCall(ctx, id, version, call.ID); err != nil {
		return d.Reply{}, false, err
	}
	if err := validateDynamicTaskCall(id, version, call, nil); err != nil {
		return d.Reply{}, false, err
	}
	if _, ok := ctx.Value(DynamicScheduleClaimKey{}).(DynamicScheduleClaim); ok {
		return s.actOnDynamicApp(ctx, id, version, call, nil)
	}
	if err := ctx.Err(); err != nil {
		return d.Reply{}, false, err
	}
	fp, err := call.Fingerprint(version)
	if err != nil {
		return d.Reply{}, false, err
	}
	key := [2]string{id, call.ID}
	v, joined := s.actions.LoadOrStore(key, &actionFlight{fingerprint: fp, done: make(chan struct{})})
	f := v.(*actionFlight)
	if fp != f.fingerprint {
		return d.Reply{}, false, d.ErrActionIDConflict
	}
	if !joined {
		call.Args = bytes.Clone(call.Args)
		go func() {
			defer close(f.done)
			defer s.actions.Delete(key)
			f.reply, f.created, f.err = s.actOnDynamicApp(context.WithoutCancel(ctx), id, version, call, nil)
		}()
	}
	select {
	case <-ctx.Done():
		return d.Reply{}, false, ctx.Err()
	case <-f.done:
		return f.reply, !joined && f.created, f.err
	}
}

type progress struct {
	store               *AppsStore
	id, version, action string
	host                d.Host
	callback            *dynamicTaskBinding
	public              bool
}

func (p progress) guard(ctx context.Context, tx *common.Tx) error {
	if err := requireDynamicEditVersion(ctx, tx, p.id, p.version); err != nil {
		return err
	}
	if err := guardDynamicAppSchedule(ctx, tx, p.id, p.version, p.action); err != nil {
		return err
	}
	if p.callback != nil {
		if err := guardDynamicTaskCallback(ctx, tx, *p.callback); err != nil {
			return err
		}
	}
	if p.public {
		if claim, ok := ctx.Value(DynamicScheduleClaimKey{}).(DynamicScheduleClaim); ok {
			return transaction.RequireDynamicPublicSearchPermission(ctx, tx, p.id, claim.Schedule.ID, p.action)
		}
		var denied bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_app_public_search_rules WHERE app_id=? AND schedule_id='' AND mode='deny')`, p.id).Scan(&denied); err != nil {
			return err
		}
		if denied {
			return d.ErrPublicSearchDenied
		}
	}
	return nil
}

func (p progress) start(ctx context.Context, fp []byte, now *time.Time) error {
	return p.store.Write(ctx, func(tx *common.Tx) error {
		if err := p.guard(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_actions VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, p.id, p.action, common.SHA256Bind(fp), common.TimeBind(*now)); err != nil {
			return err
		}
		var previous []byte
		err := tx.QueryRowContext(ctx, `SELECT unhex(action_sha256),started_at FROM active_app_actions WHERE app_id=? AND action_id=?`, p.id, p.action).Scan(&previous, common.TimeInto(now))
		if err == nil && !bytes.Equal(fp, previous) {
			return d.ErrActionIDConflict
		}
		return err
	})
}

func (p progress) invoke(ctx context.Context, index int, req d.Request, replayOnly bool) (json.RawMessage, error) {
	raw, _ := json.Marshal(req)
	signature := sha256.Sum256(raw)
	var effect string
	var result sql.NullString
	var reserved bool
	err := p.store.Write(ctx, func(tx *common.Tx) error {
		if err := p.guard(ctx, tx); err != nil {
			return err
		}
		var previous []byte
		err := tx.QueryRowContext(ctx, `SELECT unhex(call_sha256),effect_id,result_json FROM active_app_calls WHERE app_id=? AND action_id=? AND call_seq=?`, p.id, p.action, index).Scan(&previous, &effect, &result)
		if replayOnly && (errors.Is(err, sql.ErrNoRows) || err == nil && !result.Valid) {
			return d.ErrStateChanged
		}
		if errors.Is(err, sql.ErrNoRows) {
			effect = record.NewID()
			reserved = true
			_, err = tx.ExecContext(ctx, `INSERT INTO app_calls(app_id,action_id,call_seq,call_sha256,effect_id) VALUES(?,?,?,?,?)`, p.id, p.action, index, common.SHA256Bind(signature[:]), effect)
		} else if err == nil && !bytes.Equal(previous, signature[:]) {
			return d.ErrStateChanged
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if result.Valid {
		return json.RawMessage(result.String), nil
	}
	var answer json.RawMessage
	switch {
	case req.Kind == "task":
		answer, _ = json.Marshal(map[string]string{"status": "ready", "taskId": effect})
	case req.Kind == "image" && !reserved:
		// An interrupted generation may have spent quota. Only inspect its image.
		var saved bool
		if err = p.store.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_app_images WHERE app_id=? AND image_id=?)`, p.id, effect).Scan(&saved); err != nil {
			return nil, err
		}
		if saved {
			answer, _ = json.Marshal(map[string]string{"status": "ready", "imageId": effect})
		}
	case p.host != nil:
		answer, err = p.host(ctx, p.id, effect, req)
		if errors.Is(err, quota.ErrPaused) {
			// A refusal was never submitted. Only discard this uncommitted reservation.
			if releaseErr := p.store.Write(ctx, func(tx *common.Tx) error {
				if err := p.guard(ctx, tx); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, "DELETE FROM app_calls WHERE app_id=? AND action_id=? AND call_seq=? AND effect_id=? AND result_json IS NULL", p.id, p.action, index, effect)
				return err
			}); releaseErr != nil {
				return nil, releaseErr
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if len(answer) == 0 {
		answer = json.RawMessage(`{"status":"failed","code":"unavailable","reason":"能力暂不可用"}`)
	}
	if len(answer) > 48<<10 || !json.Valid(answer) {
		return nil, d.ErrOperationFailed
	}
	err = p.store.Write(ctx, func(tx *common.Tx) error {
		if err := p.guard(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE app_calls SET result_json=? WHERE effect_id=?`, string(answer), effect)
		return err
	})
	return answer, err
}

func (s *AppsStore) AppImage(ctx context.Context, app, id string, preview bool) ([]byte, error) {
	var raw []byte
	err := s.Pool.QueryRowContext(ctx, `SELECT CASE WHEN ? THEN preview ELSE content END FROM active_app_images WHERE app_id=? AND image_id=?`, preview, app, id).Scan(&raw)
	return raw, transaction.Missing(err)
}

const appImageUsage = `SELECT count(*),coalesce(sum(length(content)+length(preview)),0) FROM active_app_images WHERE app_id=?`

func (s *AppsStore) CheckImageCapacity(ctx context.Context, app string) error {
	var count, size int
	if err := s.Pool.QueryRowContext(ctx, appImageUsage, app).Scan(&count, &size); err != nil {
		return err
	}
	if count >= 32 || size >= 64<<20 {
		return d.ErrImageFull
	}
	return nil
}

func (s *AppsStore) SaveAppImage(ctx context.Context, app, id string, content, preview []byte) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var count, size int
		if err := tx.QueryRowContext(ctx, appImageUsage, app).Scan(&count, &size); err != nil {
			return err
		}
		if count >= 32 || size+len(content)+len(preview) > 64<<20 {
			return d.ErrImageFull
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO app_images VALUES(?,?,?,?)`, app, id, content, preview)
		return err
	})
}
