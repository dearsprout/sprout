package common

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Replace only string literals directly inside values. Even a valid round trip
// through a map could change escaping, whitespace or the order of fields.
func replacePromptValues(raw []byte, replace func([]byte) ([]byte, error)) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, recorderr.ErrInvalid
	}
	var out bytes.Buffer
	var offset int64
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if key != "values" {
			if err := d.Decode(&value); err != nil {
				return nil, err
			}
			continue
		}
		if start, err := d.Token(); err != nil || start != json.Delim('{') || offset != 0 {
			return nil, recorderr.ErrInvalid
		}
		for d.More() {
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			if err := d.Decode(&value); err != nil || value[0] != '"' {
				return nil, recorderr.ErrInvalid
			}
			next, err := replace(value)
			if err != nil {
				return nil, err
			}
			end := d.InputOffset()
			out.Write(raw[offset : end-int64(len(value))])
			out.Write(next)
			offset = end
		}
		if _, err := d.Token(); err != nil {
			return nil, err
		}
	}
	if offset == 0 {
		return nil, recorderr.ErrInvalid
	}
	out.Write(raw[offset:])
	return out.Bytes(), nil
}

func storePromptValues(ctx context.Context, tx *Tx, raw []byte) ([]byte, error) {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO prompt_fragments(fragment_id,body_json)
 VALUES(?,?) ON CONFLICT(fragment_id) DO NOTHING`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	return replacePromptValues(raw, func(body []byte) ([]byte, error) {
		key := SHA256Hex(body)
		if _, err := stmt.ExecContext(ctx, key, string(body)); err != nil {
			return nil, err
		}
		return json.Marshal(key)
	})
}

func StoreSnapshot(ctx context.Context, tx *Tx, raw json.RawMessage) (string, error) {
	revision := SHA256Hex(raw)
	var exists bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM prompt_snapshots WHERE snapshot_id=?)", revision).Scan(&exists)
	if err != nil || exists {
		return revision, err
	}
	manifest, err := storePromptValues(ctx, tx, raw)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO prompt_snapshots(snapshot_id,manifest_json) VALUES(?,?)", revision, string(manifest))
	return revision, err
}

// ReadSnapshot verifies both the referenced fragments and the original wire
// bytes. A missing fragment must never look like an unbound work.
func ReadSnapshot(ctx context.Context, db RunReader, revision string) (json.RawMessage, error) {
	var manifest []byte
	if err := db.QueryRowContext(ctx, "SELECT manifest_json FROM prompt_snapshots WHERE snapshot_id=?", revision).Scan(&manifest); err == sql.ErrNoRows {
		return nil, recorderr.ErrInvalid
	} else if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT fragment_id,body_json FROM prompt_fragments
 WHERE fragment_id IN (SELECT value FROM json_each(?,'$.values'))`, string(manifest))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fragments := make(map[string][]byte)
	for rows.Next() {
		var key string
		var body []byte
		if err := rows.Scan(&key, &body); err != nil {
			return nil, err
		}
		if SHA256Hex(body) != key {
			return nil, recorderr.ErrInvalid
		}
		fragments[key] = body
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	raw, err := replacePromptValues(manifest, func(ref []byte) ([]byte, error) {
		body, ok := fragments[string(ref[1:len(ref)-1])]
		if !ok {
			return nil, recorderr.ErrInvalid
		}
		return body, nil
	})
	if err != nil || SHA256Hex(raw) != revision {
		return nil, recorderr.ErrInvalid
	}
	return raw, nil
}

func BoundSnapshot(ctx context.Context, db RunReader, id string, session *string) (json.RawMessage, error) {
	var revision string
	err := db.QueryRowContext(ctx, `SELECT w.snapshot_id FROM active_work_items w WHERE w.work_id=?1 AND w.snapshot_id IS NOT NULL AND (?2 IS NULL OR w.session_id=?2)`, id, session).Scan(&revision)
	if err != nil {
		return nil, err
	}
	return ReadSnapshot(ctx, db, revision)
}

// Claim only projects model availability. Full verification precedes execution.
func BoundModel(ctx context.Context, tx *Tx, id, kind string) (string, string, error) {
	var ref, runtime string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(manifest_json,'$.definitions.Models.'||?2||'.Ref'),''),
 COALESCE(json_extract(manifest_json,'$.definitions.Models.'||?2||'.Runtime'),'')
 FROM active_work_items JOIN prompt_snapshots USING(snapshot_id) WHERE work_id=?1`, id, kind).Scan(&ref, &runtime)
	return ref, runtime, err
}
