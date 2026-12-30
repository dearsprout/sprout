// Package web persists source state and immutable private page captures.
package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type WebStore struct{ *common.DB }

var _ web.Store = (*WebStore)(nil)
var _ web.Snapshots = (*WebStore)(nil)

func (s *WebStore) UpdateState(ctx context.Context, key string, apply func(*web.State)) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var v web.State
		var raw string
		err := tx.QueryRowContext(ctx, "SELECT state_json FROM web_source_states WHERE source_id=?", key).Scan(&raw)
		if err == nil {
			err = json.Unmarshal([]byte(raw), &v)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		apply(&v)
		data, err := json.Marshal(v)
		if err != nil || string(data) == raw {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO web_source_states VALUES(?,?) ON CONFLICT(source_id) DO UPDATE SET state_json=excluded.state_json", key, string(data))
		return err
	})
}
func (s *WebStore) Cached(ctx context.Context, key string, at time.Time) ([]web.Result, bool, error) {
	var raw string
	err := s.Pool.QueryRowContext(ctx, "SELECT results_json FROM web_search_results WHERE query_sha256=? AND expires_at>?", key, common.TimeBind(at.Truncate(time.Millisecond))).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var hits []web.Result
	err = json.Unmarshal([]byte(raw), &hits)
	return hits, err == nil, err
}
func (s *WebStore) Cache(ctx context.Context, key string, hits []web.Result, expires time.Time) error {
	raw, err := json.Marshal(hits)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM web_search_results WHERE expires_at<=?", common.TimeBind(time.Now())); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO web_search_results VALUES(?,?,?)", key, common.TimeBind(expires.Truncate(time.Millisecond)), string(raw))
		return err
	})
}
func (s *WebStore) SavePublicPage(ctx context.Context, scope string, page publicweb.Page) (string, error) {
	if scope == "" {
		return "", errors.New("missing snapshot scope")
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return "", err
	}
	id := publicweb.Digest(raw)
	err = s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO web_pages VALUES(?,?,?)", scope, id, string(raw))
		return err
	})
	return id, err
}
func (s *WebStore) ReadPublicPage(ctx context.Context, scope, id string) (publicweb.Page, error) {
	var page publicweb.Page
	var raw []byte
	if err := s.Pool.QueryRowContext(ctx, "SELECT page_json FROM web_pages WHERE scope_id=? AND page_sha256=?", scope, id).Scan(&raw); err != nil {
		return page, err
	}
	if publicweb.Digest(raw) != id {
		return page, errors.New("corrupt public page")
	}
	err := json.Unmarshal(raw, &page)
	return page, err
}
