package transaction

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const AppIconKind = "app_icon"

// Resolve missing choices in one write transaction, rechecking concurrent
// assignments before matching against the current publication or a plain file.
func EnsureAppIcons(ctx context.Context, tx *common.Tx, ids []string, names map[string]string) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.session_id, COALESCE(i.data_json->>'name',''), p.title,
		COALESCE(pub.title,(SELECT substr(data_json->>'body',1,4096) FROM active_session_resources
			WHERE session_id=p.session_id AND kind='file' ORDER BY resource_id LIMIT 1),''),
		COALESCE(pub.html,''),r.resource_id,r.data_json
		`+currentAppSources+`
		LEFT JOIN active_session_resources i ON i.session_id=p.session_id AND i.kind=?4 AND i.resource_id='current'
		WHERE p.session_id IN (SELECT value FROM json_each(?1)) AND p.kind='app' AND a.archived_at IS NULL`,
		common.JsonArray(ids), StaticAppCurrent, StaticAppVersion, AppIconKind)
	if err != nil {
		return err
	}
	defer rows.Close()
	assign := make(map[string]string)
	for rows.Next() {
		var id, name, title, text, page string
		var version *string
		var raw []byte
		if err := rows.Scan(&id, &name, &title, &text, &page, &version, &raw); err != nil {
			return err
		}
		if !tx.Rules.Apps.ValidIcon(name) {
			if version != nil && page == "" {
				if static, err := decodeStaticPage(id, *version, raw); err == nil {
					text = static.Publication.Title
					page = string(static.Files[static.Publication.Entry])
				}
			}
			name = tx.Rules.Apps.MatchIcon(title, text, page)
			if !tx.Rules.Apps.ValidIcon(name) {
				return recorderr.ErrInvalid
			}
			assign[id] = name
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil || len(assign) == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json)
		SELECT key,?2,'current',json_object('name',value) FROM json_each(?1) WHERE true
		ON CONFLICT(session_id,kind,resource_id) DO UPDATE SET data_json=excluded.data_json`, common.JsonBind(assign), AppIconKind)
	if err != nil {
		return err
	}
	return notifyIconMessages(ctx, tx, assign)
}

// A single message may include several apps whose icons were just assigned.
func notifyIconMessages(ctx context.Context, tx *common.Tx, assigned map[string]string) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.session_id,m.message_id FROM active_message_parts p
 JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq) JOIN active_sessions s USING(session_id)
 WHERE s.archived_at IS NULL AND e.visibility='visible'
 AND EXISTS(SELECT 1 FROM json_each(p.cards_json) c WHERE c.value->>'kind'='app'
 AND c.value->>'id' IN (SELECT key FROM json_each(?1))) ORDER BY p.event_seq`, common.JsonBind(assigned))
	if err != nil {
		return err
	}
	type target struct{ session, id string }
	targets, err := common.CollectRows(rows, func(row common.Scanner) (target, error) {
		var m target
		err := row.Scan(&m.session, &m.id)
		return m, err
	})
	if err != nil {
		return err
	}
	for _, m := range targets {
		if err := MessageUpdated(ctx, tx, m.session, "", m.id, nil); err != nil {
			return err
		}
	}
	return nil
}

func EnsureAppIcon(ctx context.Context, tx *common.Tx, id string) (string, error) {
	names := make(map[string]string, 1)
	if err := EnsureAppIcons(ctx, tx, []string{id}, names); err != nil {
		return "", err
	}
	if names[id] == "" {
		return "", recorderr.ErrNotFound
	}
	return names[id], nil
}

func saveAppIcon(ctx context.Context, tx *common.Tx, id, name string) error {
	if !tx.Rules.Apps.ValidIcon(name) {
		return recorderr.ErrInvalid
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json)
		VALUES(?1,?2,'current',json_object('name',?3))
		ON CONFLICT(session_id,kind,resource_id) DO UPDATE SET data_json=excluded.data_json`, id, AppIconKind, name)
	return err
}

// PublishAppIcon is part of the publication transaction. Initial assignment
// is covered by session creation. An edit without a new choice keeps the old one.
func PublishAppIcon(ctx context.Context, tx *common.Tx, id, name string, editing bool) error {
	if !editing {
		return saveAppIcon(ctx, tx, id, name)
	}
	if name == "" {
		_, err := EnsureAppIcon(ctx, tx, id)
		return err
	}
	// An explicit choice fills a missing icon directly. Assigning a temporary
	// fallback first would emit two updates for each affected message.
	var old string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(i.data_json->>'name','')
 FROM active_session_settings p JOIN active_sessions a USING(session_id)
 LEFT JOIN active_session_resources i ON i.session_id=p.session_id AND i.kind=?2 AND i.resource_id='current'
 WHERE p.session_id=?1 AND p.kind='app' AND a.archived_at IS NULL`, id, AppIconKind).Scan(&old)
	if err != nil || old == name {
		return Missing(err)
	}
	if err = saveAppIcon(ctx, tx, id, name); err != nil {
		return err
	}
	if err = AppendSessionEvent(ctx, tx, chatdata.Session{ID: id, Kind: chatdata.SessionApp}, "icon_changed"); err != nil {
		return err
	}
	if err = notifyIconMessages(ctx, tx, map[string]string{id: name}); err != nil {
		return err
	}
	return NotifyAppCards(ctx, tx, id, AppCardUpdate{IconChanged: true})
}

type AppCardUpdate struct {
	AppID        string `json:"appId"`
	PreviewReady bool   `json:"previewReady,omitempty"`
	IconChanged  bool   `json:"iconChanged,omitempty"`
}

// Each session owns its event so that deleting one never pins another session.
func NotifyAppCards(ctx context.Context, tx *common.Tx, id string, update AppCardUpdate) error {
	update.AppID = id
	body, err := json.Marshal(update)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT r.session_id
			FROM active_message_parts r JOIN active_sessions a USING(session_id), json_each(r.cards_json) link
			WHERE r.session_id<>?1 AND a.archived_at IS NULL
			AND link.value->>'kind'='app' AND link.value->>'id'=?1`, id)
	if err != nil {
		return err
	}
	chats, err := common.CollectRows(rows, func(row common.Scanner) (string, error) {
		var chat string
		err := row.Scan(&chat)
		return chat, err
	})
	if err != nil {
		return err
	}
	for _, session := range append(chats, id) {
		if err := AppendEvent(ctx, tx, session, "", "app.updated", "", "", body); err != nil {
			return err
		}
	}
	return nil
}
