package common

import (
	"context"
	_ "embed"
	"fmt"
	"maps"
	"strings"
)

//go:embed migrate_59.sql
var rebuild59 string

func migrate59(ctx context.Context, tx *Tx) error {
	fk, err := ScanScalar[bool](tx.QueryRowContext(ctx, "PRAGMA foreign_keys"))
	if err != nil {
		return err
	}
	if fk {
		return fmt.Errorf("schema 59 requires an isolated migration connection")
	}
	if err := checkWork59(ctx, tx); err != nil {
		return err
	}
	before, err := migrationRowCounts(ctx, tx)
	if err != nil {
		return err
	}
	for _, table := range []string{"work_requests", "work_submissions", "work_prompt_bindings"} {
		delete(before, table)
	}

	// ALTER validates all views and triggers, including indirect dependants.
	// Restore them in creation order after all five tables have their final names.
	rows, err := tx.QueryContext(ctx, `SELECT type,name,sql FROM sqlite_schema WHERE sql IS NOT NULL AND
 (type IN ('view','trigger') OR (type='index' AND tbl_name IN ('agents','sessions','chat_events','job_runs','work_items'))) ORDER BY rowid`)
	if err != nil {
		return err
	}
	type object struct{ kind, name, ddl string }
	objects, err := CollectRows(rows, func(row Scanner) (o object, err error) { err = row.Scan(&o.kind, &o.name, &o.ddl); return })
	if err != nil {
		return err
	}
	for _, o := range objects {
		if o.kind == "index" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `DROP `+o.kind+` IF EXISTS "`+strings.ReplaceAll(o.name, `"`, `""`)+`"`); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, rebuild59); err != nil {
		return err
	}
	for _, o := range objects {
		if _, err = tx.ExecContext(ctx, o.ddl); err != nil {
			return fmt.Errorf("restore %s: %w", o.name, err)
		}
	}
	after, err := migrationRowCounts(ctx, tx)
	if err != nil {
		return err
	}
	if !maps.Equal(before, after) {
		return fmt.Errorf("schema 59 changed table row counts")
	}
	result, err := ScanScalar[string](tx.QueryRowContext(ctx, "PRAGMA quick_check"))
	if err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("schema 59 quick_check failed: %s", result)
	}
	return nil
}

func checkWork59(ctx context.Context, tx *Tx) error {
	check := func(columns, from string) error {
		n, err := ScanScalar[int64](tx.QueryRowContext(ctx, "SELECT count(*) FROM "+from))
		if err != nil {
			return fmt.Errorf("%s: %w", columns, err)
		}
		if n != 0 {
			return fmt.Errorf("%s 不符合合并条件，共 %d 行", columns, n)
		}
		return nil
	}
	// All five source IDs are primary keys. Check both directions, including
	// work belonging to retired sessions. Request IDs must also equal work IDs.
	if err := check("work_items.request_id / work_items.work_id", "work_items WHERE request_id IS NOT work_id"); err != nil {
		return err
	}
	for _, ref := range []struct{ table, key string }{
		{"work_requests", "request_id"}, {"work_submissions", "work_id"}, {"work_executions", "work_id"}, {"work_prompt_bindings", "work_id"},
	} {
		cols := "work_items.work_id / " + ref.table + "." + ref.key
		join := " ON r." + ref.key + "=w.work_id"
		if err := check(cols, "work_items w LEFT JOIN "+ref.table+" r"+join+" WHERE r."+ref.key+" IS NULL"); err != nil {
			return err
		}
		if err := check(cols, ref.table+" r LEFT JOIN work_items w"+join+" WHERE w.work_id IS NULL"); err != nil {
			return err
		}
	}
	const submissions = "work_items w JOIN work_submissions s USING(work_id) WHERE "
	// Finished work keeps the context it actually ran with, provided both copies
	// have one. Otherwise repeat an ignored path so the difference is reported.
	const finishedContext = `iif(w.status IN ('completed','failed','cancelled') AND s.submission_json->>'inheritedContext'<>'' AND w.metadata_json->>'inheritedContext'<>'',
 '$.inheritedContext','$.inheritedSources')`
	// At admission both JSON values are identical. The queue extends the list
	// of inherited URLs and adds runtime fields only to the live metadata.
	for _, test := range []struct{ columns, from string }{
		{"work_submissions.kind / work_items.kind", submissions + "s.kind IS NOT w.kind"},
		{"work_submissions.agent_id / work_items.agent_id", submissions + "s.agent_id IS NOT w.agent_id"},
		{"work_submissions.status / work_items.status", submissions + `CASE w.status
 WHEN 'queued' THEN s.status NOT IN ('accepted','queued','attached')
 WHEN 'running' THEN s.status<>'attached'
 ELSE w.status NOT IN ('completed','failed','cancelled') OR s.status<>w.status END`},
		{"work_submissions.conversation_generation", "work_submissions WHERE conversation_generation<>1"},
		{"work_submissions.routing_scope", "work_submissions WHERE routing_scope<>'session'"},
		{"work_items.request_origin", "work_items WHERE request_origin IS NOT NULL"},
		{"work_items.transcript_surface", "work_items WHERE transcript_surface IS NOT NULL"},
		{"work_items.root_session_id / work_items.session_id", "work_items WHERE root_session_id IS NOT NULL AND root_session_id IS NOT session_id"},
		{"work_items.source", "work_items WHERE source IS NOT NULL AND source<>'local'"},
		{"work_items.preemptibility", "work_items WHERE preemptibility<>'cooperative'"},
		{"work_requests.request_origin", "work_requests WHERE request_origin<>'local'"},
		{"work_requests.parent_request_id / work_items.parent_work_id", "work_requests r JOIN work_items w ON r.request_id=w.work_id WHERE r.parent_request_id IS NOT w.parent_work_id"},
		{"agents.request_id", "agents WHERE request_id IS NOT NULL"},
		{"chat_events.parent_request_id", "chat_events WHERE parent_request_id IS NOT NULL"},
		{"chat_events.root_request_id", "chat_events WHERE root_request_id IS NOT NULL"},
		// Delegation merges and sorts the encoded URL list. Order and duplicates
		// can change, but the live list must retain every original source.
		{"work_submissions.submission_json / work_items.metadata_json (inheritedSources)", submissions + `CASE
 WHEN s.submission_json->>'inheritedSources' IS w.metadata_json->>'inheritedSources' THEN 0
 WHEN s.submission_json->>'inheritedSources' IS NULL THEN 0
 WHEN NOT json_valid(s.submission_json->>'inheritedSources') THEN 1
 WHEN json_type(s.submission_json->>'inheritedSources')='null' THEN 0
 WHEN NOT coalesce(json_valid(w.metadata_json->>'inheritedSources'),0) THEN 1
 ELSE EXISTS (
 SELECT value FROM json_each(s.submission_json->>'inheritedSources')
 EXCEPT SELECT value FROM json_each(w.metadata_json->>'inheritedSources')
 ) END`},
		// searchSetupOffer and browserSearchesUsed were written by early versions
		// and have no reader.
		{"work_submissions.submission_json / work_items.metadata_json", submissions + `s.submission_json<>w.metadata_json AND NOT json_equal(
 json_remove(s.submission_json,'$.inheritedSources','$.searchSetupOffer',` + finishedContext + `),
 json_remove(w.metadata_json,'$.inheritedSources','$.modelOutput','$.quotaProvider','$.pendingInstallFrom','$.activityStopped','$.browserInputWindows','$.browserSearchesUsed',
 ` + finishedContext + `))`},
	} {
		if err := check(test.columns, test.from); err != nil {
			return err
		}
	}
	return nil
}
