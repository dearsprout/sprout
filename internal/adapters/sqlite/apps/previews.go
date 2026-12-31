package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Read the latest attempt first, even when its audit was invalidated.
func (s *AppsStore) DraftFrame(ctx context.Context, session, id string, index int) (media.ModelImage, error) {
	var refs []media.ModelImage
	err := s.Pool.QueryRowContext(ctx, `SELECT coalesce(b.payload_json->'images','[]') FROM active_work_items w JOIN work_records b USING(work_id)
 JOIN active_sessions a USING(session_id)
 WHERE w.session_id=?1 AND a.archived_at IS NULL AND w.kind='subagent' AND b.domain=?2 AND b.payload_json->>'id'=?3
 AND coalesce(b.payload_json->>'auditCallId','')<>'' AND b.payload_json->>'published' IS NULL AND b.payload_json->>'fromIdea' IS NOT 1
 AND NOT EXISTS(SELECT 1 FROM active_work_items n WHERE n.session_id=w.session_id AND n.metadata_json->>'previousRunId'=w.work_id)
 ORDER BY w.created_at DESC,w.rowid DESC LIMIT 1`, session, builderRole, id).Scan(common.JsonInto(&refs))
	if err != nil {
		return media.ModelImage{}, transaction.Missing(err)
	}
	if index < 0 || index >= len(refs) {
		return media.ModelImage{}, recorderr.ErrNotFound
	}
	return refs[index], nil
}

func (s *AppsStore) AppPreviewVersion(ctx context.Context, id string) (string, error) {
	return transaction.AppPreviewVersion(ctx, s.Pool, id)
}

func (s *AppsStore) AppPreviewSource(ctx context.Context, id string) (appsdata.PreviewSource, error) {
	// Capture the dynamic publication and state in one read transaction. Queries
	// below evaluate copies of this state even if the real app changes later.
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return appsdata.PreviewSource{}, err
	}
	defer func() { _ = tx.Rollback() }()
	snapshot, err := DynamicSnapshot(ctx, tx, id)
	if err == nil {
		var html string
		if err := tx.QueryRowContext(ctx, `SELECT html FROM active_app_publications WHERE app_id=?1 AND publication_id=?2`, id, snapshot.Version).Scan(&html); err != nil {
			return appsdata.PreviewSource{}, err
		}
		if err := tx.Commit(); err != nil {
			return appsdata.PreviewSource{}, err
		}
		now := time.Now()
		return appsdata.PreviewSource{Version: fmt.Sprintf("%s:%d", snapshot.Version, snapshot.Revision), HTML: html,
			Query: func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
				call := dynamicdata.Call{Name: name, Args: args}
				if err := call.Normalize(false); err != nil {
					return nil, err
				}
				out, err := s.Rules.Programs.Evaluate(ctx, snapshot.Program, snapshot.Definition, call, append(json.RawMessage(nil), snapshot.State...), false, now, dynamicdata.Execution{})
				if err != nil {
					return nil, err
				}
				reply, err := json.Marshal(dynamicdata.Reply{Data: out.Data, Revision: snapshot.Revision})
				return reply, err
			}}, nil
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return appsdata.PreviewSource{}, err
	}
	page, err := transaction.LoadStaticPage(ctx, tx, id, "")
	if err == nil {
		return appsdata.PreviewSource{Version: page.Publication.Version, HTML: string(page.Files[page.Publication.Entry])}, tx.Commit()
	}
	return appsdata.PreviewSource{}, err
}

const previewKind = "app_preview_image"

func (s *AppsStore) LoadAppPreview(ctx context.Context, id string, variant appsdata.PreviewVariant) (appsdata.PreviewImage, error) {
	var image appsdata.PreviewImage
	err := s.Pool.QueryRowContext(ctx, `SELECT r.data_json FROM active_session_resources r
		JOIN active_sessions a USING(session_id) JOIN active_session_settings p USING(session_id)
		WHERE r.session_id=?1 AND r.kind=?2 AND r.resource_id=?3 AND a.archived_at IS NULL AND p.kind='app'`, id, previewKind, variant.ResourceID()).Scan(common.JsonInto(&image))
	return image, transaction.Missing(err)
}

// Check the same source precedence as AppPreviewSource inside the write
// transaction. A publication, rename or action cannot race the save/notification.
func checkPreviewVersion(ctx context.Context, tx *common.Tx, id, version string) error {
	var current string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(
		d.publication_id || ':' || d.revision, h.data_json->>'version', '')
		FROM active_sessions a JOIN active_session_settings p USING(session_id)
		LEFT JOIN active_apps d ON d.app_id=a.session_id
		LEFT JOIN active_session_resources h ON h.session_id=a.session_id AND h.kind=?2 AND h.resource_id='current'
		WHERE a.session_id=?1 AND p.kind='app' AND a.archived_at IS NULL`, id, transaction.StaticAppCurrent).Scan(&current)
	if err != nil {
		return transaction.Missing(err)
	}
	if current == "" || current != version {
		return appsdata.ErrPreviewChanged
	}
	return nil
}

const previewSourceKind = "app_preview_source"

func (s *AppsStore) SaveAppPreview(ctx context.Context, id string, variant appsdata.PreviewVariant, version string, card appsdata.PreviewImage, original []byte) error {
	if !variant.Valid() || len(card.PNG) > appsdata.PreviewCardLimit || len(card.PNG) == 0 || len(card.Key) != 64 || len(original) == 0 || len(original) > appsdata.PreviewSourceLimit {
		return recorderr.ErrInvalid
	}
	raw, err := json.Marshal(card)
	if err != nil {
		return err
	}
	src, err := json.Marshal(appsdata.PreviewImage{Key: card.Key, PNG: original})
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := checkPreviewVersion(ctx, tx, id, version); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json)
			VALUES(?1,?2,?3,?4),(?1,?5,?3,?6)
			ON CONFLICT(session_id,kind,resource_id) DO UPDATE SET data_json=excluded.data_json`, id, previewKind, variant.ResourceID(), string(raw), previewSourceKind, string(src))
		return err
	})
}

func (s *AppsStore) NotifyAppPreview(ctx context.Context, id, version string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := checkPreviewVersion(ctx, tx, id, version); err != nil {
			return err
		}
		return transaction.NotifyAppCards(ctx, tx, id, transaction.AppCardUpdate{PreviewReady: true})
	})
}
