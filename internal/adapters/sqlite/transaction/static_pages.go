package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const StaticAppVersion = "static_app_page_version"

const StaticAppCurrent = "static_app_page_current"

func PublishStaticPage(ctx context.Context, tx *common.Tx, page appsdata.StaticPage, at time.Time) (appsdata.StaticPublication, error) {
	if err := tx.Rules.Apps.ValidatePageScripts(ctx, string(page.Files[page.Publication.Entry])); err != nil {
		return appsdata.StaticPublication{}, err
	}
	if !page.Verify(page.Publication.AppID, page.Publication.Version) {
		return appsdata.StaticPublication{}, recorderr.ErrInvalid
	}
	page.Publication.PublishedAt = at.UTC()
	meta := page.Publication
	before, err := AppPages(ctx, tx, []string{meta.AppID})
	if err != nil {
		return appsdata.StaticPublication{}, err
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return appsdata.StaticPublication{}, fmt.Errorf("encode static app version: %w", err)
	}
	tag, err := tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json)
		VALUES(?1,?2,?3,?4) ON CONFLICT(session_id,kind,resource_id) DO NOTHING`,
		meta.AppID, StaticAppVersion, meta.Version, string(raw))
	if err != nil {
		return appsdata.StaticPublication{}, fmt.Errorf("insert static app version: %w", err)
	}
	if common.Affected(tag) == 0 {
		existing, err := LoadStaticPage(ctx, tx, meta.AppID, meta.Version)
		if err != nil {
			return appsdata.StaticPublication{}, fmt.Errorf("read existing static app version: %w", err)
		}
		meta = existing.Publication
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json)
		VALUES(?1,?2,'current',json_object('version',?3))
		ON CONFLICT(session_id,kind,resource_id) DO UPDATE SET data_json=excluded.data_json`,
		meta.AppID, StaticAppCurrent, meta.Version); err != nil {
		return appsdata.StaticPublication{}, fmt.Errorf("advance static app publication: %w", err)
	}
	tx.AppChanged(meta.AppID, false)
	if before[meta.AppID] == "dynamic" {
		return meta, nil
	}
	return meta, NotifyPageChange(ctx, tx, meta.AppID, before[meta.AppID], "static")
}

func LoadStaticPage(ctx context.Context, db RowQueryer, id, version string) (appsdata.StaticPage, error) {
	var raw []byte
	var actual, title string
	err := db.QueryRowContext(ctx, `SELECT r.resource_id,r.data_json,p.title
		FROM active_session_resources r JOIN active_sessions a USING(session_id)
		JOIN active_session_settings p USING(session_id)
		WHERE r.session_id=?1 AND r.kind=?3 AND p.kind='app' AND a.archived_at IS NULL
		AND r.resource_id=COALESCE(NULLIF(?2,''), (
			SELECT h.data_json->>'version' FROM active_session_resources h
			WHERE h.session_id=r.session_id AND h.kind=?4 AND h.resource_id='current'
		))`, id, version, StaticAppVersion, StaticAppCurrent).Scan(&actual, &raw, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return appsdata.StaticPage{}, recorderr.ErrNotFound
	}
	if err != nil {
		return appsdata.StaticPage{}, fmt.Errorf("read static app: %w", err)
	}
	page, err := decodeStaticPage(id, actual, raw)
	if err != nil {
		return appsdata.StaticPage{}, err
	}
	page.SessionTitle = title
	return page, nil
}

// Apply the same integrity check to single and batched reads.
func decodeStaticPage(id, actual string, raw []byte) (appsdata.StaticPage, error) {
	var page appsdata.StaticPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return appsdata.StaticPage{}, fmt.Errorf("decode static app: %w", err)
	}
	if !page.Verify(id, actual) {
		return appsdata.StaticPage{}, errors.New("stored static app failed integrity check")
	}
	return page, nil
}
