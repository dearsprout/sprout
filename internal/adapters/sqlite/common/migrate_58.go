package common

import (
	"context"
	_ "embed"
	"fmt"
	"maps"
	"strings"
)

// All replacements keep the original rowid and have no AUTOINCREMENT key.
// All sequence-bearing tables are changed in place by ALTER TABLE.
//
//go:embed migrate_58.sql
var rebuild58 string

func migrate58(ctx context.Context, tx *Tx) error {
	fk, err := ScanScalar[bool](tx.QueryRowContext(ctx, "PRAGMA foreign_keys"))
	if err != nil {
		return err
	}
	if fk {
		return fmt.Errorf("table rebuild requires an isolated connection with foreign keys disabled")
	}
	// Compare exact defaults, including NULL, before changing any schema object.
	for _, field := range []struct {
		table, column string
		value         any
	}{
		{"avatar_state", "static_frame_paths_json", "[]"},
		{"avatar_state", "video_variants_json", "{}"},
		{"avatar_state", "dark_video_variants_json", "{}"},
		{"avatar_state", "video_variant_repair_json", "{}"},
		{"avatar_state", "dark_video_variant_repair_json", "{}"},
		{"avatar_state", "image_variant_assets_json", `{"assets":[]}`},
		{"avatar_state", "avatar_asset_repair_json", `{"repairs":[]}`},
		{"avatar_state", "choreography_profile_json", nil},
		{"avatar_state", "finalization_id", nil},
		{"avatar_state", "advanced_avatar_variants_json", "{}"},
		{"avatar_state", "avatar_visual_metadata_json", nil},
		{"approval_summaries", "is_backfill", 0},
	} {
		q := "SELECT EXISTS(SELECT 1 FROM " + field.table + " WHERE " + field.column + " IS NOT ?)"
		used, err := ScanScalar[bool](tx.QueryRowContext(ctx, q, field.value))
		if err != nil {
			return err
		}
		if used {
			return fmt.Errorf("拒绝删除含非默认数据的列 %s.%s", field.table, field.column)
		}
	}
	before, err := migrationRowCounts(ctx, tx)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `
ALTER TABLE jobs RENAME COLUMN enabled TO is_enabled;
ALTER TABLE feed_schedule RENAME COLUMN enabled TO is_enabled;
ALTER TABLE ios_capabilities RENAME COLUMN enabled TO is_enabled;
ALTER TABLE ios_notification_settings RENAME COLUMN enabled TO is_enabled;
ALTER TABLE permission_website_catalog RENAME COLUMN enabled TO is_enabled;
ALTER TABLE skill_policies RENAME COLUMN enabled TO is_enabled;
ALTER TABLE web_push_subscriptions RENAME COLUMN enabled TO is_enabled;
ALTER TABLE permission_website_defaults RENAME COLUMN includes_subdomains TO is_subdomain_included;
ALTER TABLE tool_calls RENAME COLUMN tool_call_id TO tool_call_seq;
ALTER TABLE tool_outputs RENAME COLUMN tool_output_id TO tool_output_seq;
ALTER TABLE context_items RENAME COLUMN context_item_id TO context_item_seq;
ALTER TABLE context_items RENAME COLUMN tool_call_id TO tool_call_seq;
ALTER TABLE context_items RENAME COLUMN tool_output_id TO tool_output_seq;
ALTER TABLE idea_reconciliations RENAME COLUMN reconciliation_id TO reconciliation_seq;
ALTER TABLE mailbox_settings RENAME COLUMN revision TO settings_token;
ALTER TABLE voice_incoming_calls RENAME COLUMN content TO body;
DROP VIEW feed_visible_posts;
DROP TRIGGER sessions_reject_retired;
DROP TRIGGER goals_skip_deleted;
DROP TRIGGER message_deletions_unbind_threads_on_withdrawal;
ALTER TABLE sessions ADD COLUMN deleted_at DATETIME;
ALTER TABLE goals ADD COLUMN deleted_at DATETIME;
ALTER TABLE messages ADD COLUMN deleted_at DATETIME;
ALTER TABLE feed_posts ADD COLUMN deleted_at DATETIME;
ALTER TABLE feed_continuation_receipts ADD COLUMN deleted_at DATETIME;
INSERT INTO sessions(session_id,created_at,updated_at,deleted_at)
 SELECT session_id,deleted_at,deleted_at,deleted_at FROM retired_sessions;
INSERT INTO goals(session_id,goal_id,body,status,revision,source,deleted_at)
 SELECT session_id,goal_id,'','archived',revision,source,utc_now() FROM goal_deletions;
UPDATE messages SET deleted_at=d.at FROM (SELECT event_seq,min(deleted_at) AS at FROM message_deletions GROUP BY event_seq) d
 WHERE messages.event_seq=d.event_seq;
UPDATE feed_posts SET deleted_at=d.deleted_at FROM feed_post_tombstones d WHERE feed_posts.post_id=d.post_id;
UPDATE feed_continuation_receipts SET deleted_at=d.deleted_at FROM feed_post_tombstones d WHERE feed_continuation_receipts.post_id=d.post_id;
DROP TABLE retired_sessions;
DROP TABLE goal_deletions;
DROP TABLE message_deletions;
DROP TABLE feed_post_tombstones;
ALTER TABLE input_stickers RENAME TO work_input_stickers;
ALTER TABLE approval_summaries DROP COLUMN is_backfill;
`); err != nil {
		return err
	}
	before["work_input_stickers"] = before["input_stickers"]
	before["sessions"] += before["retired_sessions"]
	before["goals"] += before["goal_deletions"]
	for _, old := range []string{"input_stickers", "retired_sessions", "goal_deletions", "message_deletions", "feed_post_tombstones"} {
		delete(before, old)
	}

	// ALTER has now updated references. Preserve attached objects that DROP
	// TABLE removes, including any indexes beyond the initial schema.
	rows, err := tx.QueryContext(ctx, `SELECT sql FROM sqlite_schema
 WHERE (tbl_name IN ('avatar_state','job_inputs','approvals') OR name='session_resources_notify_page_removal') AND type IN ('index','trigger') AND sql IS NOT NULL
 ORDER BY rowid`)
	if err != nil {
		return err
	}
	objects, err := CollectRows(rows, ScanScalar[string])
	if err != nil {
		return err
	}
	// Even a non-page DELETE initializes the inventory sequence via the trigger.
	if _, err = tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS session_resources_notify_page_removal"); err != nil {
		return err
	}
	hooks, err := ScanScalar[int64](tx.QueryRowContext(ctx, "SELECT count(*) FROM session_resources WHERE kind='hook'"))
	if err != nil {
		return err
	}
	before["session_resources"] -= hooks
	before["watchers"], before["watcher_runs"] = hooks, 0
	if _, err = tx.ExecContext(ctx, rebuild58); err != nil {
		return err
	}
	for _, ddl := range objects {
		if _, err = tx.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	// Install visibility triggers only after the historical rows are in place.
	ddl, err := Schema.ReadFile("visibility.sql")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, string(ddl)); err != nil {
		return err
	}
	after, err := migrationRowCounts(ctx, tx)
	if err != nil {
		return err
	}
	if !maps.Equal(before, after) {
		return fmt.Errorf("schema migration changed table row counts")
	}
	return nil
}

func migrationRowCounts(ctx context.Context, tx *Tx) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name NOT GLOB 'sqlite_*'`)
	if err != nil {
		return nil, err
	}
	tables, err := CollectRows(rows, ScanScalar[string])
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		query := `SELECT count(*) FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`
		if counts[table], err = ScanScalar[int64](tx.QueryRowContext(ctx, query)); err != nil {
			return nil, err
		}
	}
	return counts, nil
}
