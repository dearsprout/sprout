package transaction

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

// Match the two current publication reads. A head without its exact version
// is not a published page. ?2 and ?3 bind the two static resource kinds.
const currentAppSources = `FROM active_session_settings p JOIN active_sessions a USING(session_id)
		LEFT JOIN active_apps d ON d.app_id=p.session_id
		LEFT JOIN active_app_publications pub ON pub.app_id=d.app_id AND pub.publication_id=d.publication_id
		LEFT JOIN active_session_resources h ON h.session_id=p.session_id AND h.kind=?2 AND h.resource_id='current'
		LEFT JOIN active_session_resources r ON r.session_id=h.session_id AND r.kind=?3 AND r.resource_id=h.data_json->>'version'`

const currentPageFilter = `p.kind='app' AND a.archived_at IS NULL
		AND (pub.publication_id IS NOT NULL OR r.resource_id IS NOT NULL)`

// AppPreviewVersion checks the live session and exact publication without
// loading program, state, HTML or PNG bytes. Prefer the dynamic publication
// just as the full preview read does.
func AppPreviewVersion(ctx context.Context, db RowQueryer, id string) (string, error) {
	var version string
	err := db.QueryRowContext(ctx, `SELECT coalesce(pub.publication_id || ':' || d.revision, r.resource_id)
		`+currentAppSources+` WHERE p.session_id=?1 AND `+currentPageFilter,
		id, StaticAppCurrent, StaticAppVersion).Scan(&version)
	return version, Missing(err)
}

// AppHead reads only publication metadata, including for static pages.
func AppHead(ctx context.Context, db RowQueryer, id string) (kind, version string, err error) {
	err = db.QueryRowContext(ctx, `SELECT CASE WHEN pub.publication_id IS NULL THEN 'static' ELSE 'dynamic' END,
 coalesce(pub.publication_id,r.resource_id) `+currentAppSources+` WHERE p.session_id=?1 AND `+currentPageFilter,
		id, StaticAppCurrent, StaticAppVersion).Scan(&kind, &version)
	return kind, version, Missing(err)
}

// DynamicPublication decodes both the definition and publication time.
func readableDynamicPublication(definition []byte, at any) bool {
	var published common.Time
	return definition != nil && published.Scan(at) == nil && published.Valid && json.Unmarshal(definition, new(dynamicdata.Definition)) == nil
}

// AppPages resolves current publications in one snapshot. A current pointer
// alone is insufficient. Never load dynamic programs, HTML or application state.
func AppPages(ctx context.Context, db common.Queryer, ids []string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.session_id, pub.definition_json, pub.published_at, r.resource_id, r.data_json
		`+currentAppSources+`
		WHERE p.session_id IN (SELECT value FROM json_each(?1)) AND `+currentPageFilter, common.JsonArray(ids), StaticAppCurrent, StaticAppVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pages := make(map[string]string, len(ids))
	for rows.Next() {
		var id string
		var definition, raw []byte
		var at any
		var version *string
		if err := rows.Scan(&id, &definition, &at, &version, &raw); err != nil {
			return nil, err
		}
		if readableDynamicPublication(definition, at) {
			pages[id] = "dynamic"
		} else if version != nil {
			if _, err := decodeStaticPage(id, *version, raw); err == nil {
				pages[id] = "static"
			}
		}
	}
	return pages, rows.Err()
}

// RecentAppPages uses the same visibility, precedence and integrity checks
// as AppPages. Keep programs, live state and earlier versions out of the read.
func RecentAppPages(ctx context.Context, db common.Queryer, limit int) ([]appsdata.PublishedPage, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.session_id, p.title, pub.definition_json, pub.published_at, COALESCE(pub.html,''), r.resource_id, r.data_json
		`+currentAppSources+`
		WHERE `+currentPageFilter+`
		ORDER BY a.updated_at DESC, p.session_id LIMIT ?1`, limit, StaticAppCurrent, StaticAppVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []appsdata.PublishedPage
	for rows.Next() {
		var page appsdata.PublishedPage
		var id string
		var definition, raw []byte
		var at any
		var version *string
		if err := rows.Scan(&id, &page.Title, &definition, &at, &page.HTML, &version, &raw); err != nil {
			return nil, err
		}
		if !readableDynamicPublication(definition, at) {
			if version == nil {
				continue
			}
			static, err := decodeStaticPage(id, *version, raw)
			if err != nil {
				continue
			}
			page.HTML = string(static.Files[static.Publication.Entry])
		}
		pages = append(pages, page)
	}
	return pages, rows.Err()
}

// Notify the directory in the publication transaction. Replacing a version
// within the same page type needs no directory refresh.
func NotifyPageChange(ctx context.Context, tx *common.Tx, id, before, after string) error {
	if before == after {
		return nil
	}
	return AppendSessionEvent(ctx, tx, chatdata.Session{ID: id, Kind: chatdata.SessionApp}, "page_changed")
}
