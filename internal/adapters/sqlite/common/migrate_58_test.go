package common

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func migrationDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "fixture.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func execFixture(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Pool.ExecContext(t.Context(), sql); err != nil {
		t.Fatal(err)
	}
}

var renamedTables58 = map[string]string{
	"input_stickers": "work_input_stickers",
}

// The fixture freezes all affected definitions from schema 57. Reuse the
// untouched DDL and seed so tests don't need Git or a second full schema.
func version57(t *testing.T) *DB {
	t.Helper()
	db := migrationDB(t)
	read := func(name string) string {
		t.Helper()
		contents, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(contents)
	}
	schema := regexp.MustCompile(`(?ms)^CREATE TABLE "watchers" .*?^CREATE INDEX watcher_history [^;]+;`).ReplaceAllString(schema58(t), "")
	definitions := regexp.MustCompile(`(?ms)^CREATE TABLE "([^"]+)" \(.*?^\);`).FindAllStringSubmatch(read("testdata/schema57.sql"), -1)
	if len(definitions) != 28 {
		t.Fatal("incomplete schema 57 fixture")
	}
	for _, definition := range definitions {
		name := definition[1]
		if current, ok := renamedTables58[name]; ok {
			name = current
		}
		stmt := regexp.MustCompile(`(?ms)^CREATE TABLE "` + name + `" \(.*?^\);`)
		if !stmt.MatchString(schema) {
			schema += "\n" + definition[0] + "\n"
			continue
		}
		schema = stmt.ReplaceAllStringFunc(schema, func(string) string { return definition[0] })
	}
	objects := strings.ReplaceAll(read("objects.sql"), "WHERE is_enabled;", "WHERE enabled;") + read("testdata/visibility57.sql")
	seed := strings.ReplaceAll(read("seed.sql"), `"is_enabled"`, `"enabled"`)
	execFixture(t, db, schema+objects+seed+"\nPRAGMA user_version=57;")
	execFixture(t, db, read("testdata/rows57.sql"))
	return db
}

func strings58(t *testing.T, db *DB, q string) []string {
	t.Helper()
	rows, err := db.Pool.QueryContext(t.Context(), q)
	if err != nil {
		t.Fatal(q, err)
	}
	values, err := CollectRows(rows, ScanScalar[string])
	if err != nil {
		t.Fatal(q, err)
	}
	return values
}

func structure58(t *testing.T, db *DB) map[string]string {
	t.Helper()
	info := map[string]string{}
	// SQLite quotes renamed identifiers and leaves whitespace after DROP COLUMN.
	quoted := regexp.MustCompile(`"([a-z_][a-z_0-9]*)"`)
	for _, line := range strings58(t, db, `SELECT type||' '||name||' '||tbl_name||'|'||coalesce(sql,'') FROM sqlite_schema`) {
		key, ddl, _ := strings.Cut(line, "|")
		info[key] = strings.Join(strings.Fields(quoted.ReplaceAllString(ddl, "$1")), " ")
	}
	for _, q := range []string{
		`SELECT json_array(m.name,x.cid,x.name,x.type,x."notnull",x.dflt_value,x.pk,x.hidden) FROM sqlite_schema m,pragma_table_xinfo(m.name) x WHERE m.type IN ('table','view')`,
		`SELECT json_array(m.name,x.id,x.seq,x."table",x."from",x."to",x.on_update,x.on_delete,x.match) FROM sqlite_schema m,pragma_foreign_key_list(m.name) x WHERE m.type='table'`,
		`SELECT json_array(m.name,x.seqno,x.cid,x.name,x.desc,x.coll,x.key) FROM sqlite_schema m,pragma_index_xinfo(m.name) x WHERE m.type='index'`,
	} {
		for _, line := range strings58(t, db, q) {
			info[line] = "present"
		}
	}
	return info
}

func checkStructure58(t *testing.T, db *DB, want map[string]string) {
	t.Helper()
	got := structure58(t, db)
	for key, ddl := range want {
		if other, ok := got[key]; !ok || other != ddl {
			t.Errorf("schema difference %s\n%q\nwant %q", key, other, ddl)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected schema entry %s", key)
		}
	}
}

// Compare every retained value, its storage type, and the original rowid.
// The schema check above independently verifies column names and order.
func rows58(t *testing.T, db *DB, project bool) map[string][]string {
	t.Helper()
	snapshots := map[string][]string{}
	for _, table := range strings.Fields(`jobs job_inputs job_run_limits feed_schedule feed_settings ios_capabilities ios_notification_settings
 permission_website_catalog permission_website_defaults skill_policies web_push_subscriptions tool_calls tool_outputs
 context_items idea_reconciliations mailbox_settings voice_incoming_calls voice_tasks
 work_input_stickers avatar_state avatar_working_state approvals approval_summaries session_resources sqlite_sequence`) {
		from := table
		if project {
			for old, name := range renamedTables58 {
				if name == table {
					from = old
				}
			}
		}
		cols := []string{"rowid"}
		for _, col := range strings58(t, db, `SELECT name FROM pragma_table_info('`+from+`') ORDER BY cid`) {
			if project {
				switch from + "." + col {
				case "job_inputs.title":
					col = "CASE title WHEN '预定任务' THEN '定时任务' ELSE title END"
				case "approval_summaries.is_backfill":
					continue
				}
				if table == "avatar_state" && (strings.HasSuffix(col, "_json") || col == "finalization_id") {
					continue
				}
			}
			cols = append(cols, "typeof("+col+"),quote("+col+")")
		}
		if project && table == "session_resources" {
			from += " WHERE kind<>'hook'"
		}
		list := strings58(t, db, "SELECT json_array("+strings.Join(cols, ",")+") FROM "+from+" ORDER BY rowid")
		if len(list) == 0 {
			t.Fatal("missing fixture for " + from)
		}
		snapshots[table] = list
	}
	return snapshots
}

func TestUpgrade57Through59(t *testing.T) {
	ctx := t.Context()
	db := version57(t)
	path := strings58(t, db, "SELECT file FROM pragma_database_list WHERE name='main'")[0]
	if err := CheckFile(ctx, path); err == nil || !strings.Contains(err.Error(), "sprout migrate") {
		t.Fatal(err)
	}
	if v, err := FileVersion(ctx, path); err != nil || v != 57 {
		t.Fatal(v, err)
	}
	want := rows58(t, db, true)
	fresh := migrationDB(t)
	if err := fresh.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(ctx, path); err != nil {
		t.Fatal(err)
	}
	checkStructure58(t, db, structure58(t, fresh))
	if got := strings58(t, db, `SELECT json_array(session_id,watcher_id,trigger_kind,match_text,notification,is_enabled) FROM watchers`); !slices.Equal(got, []string{`["main","watch-id","event","hook","预定任务",1]`}) {
		t.Fatal(got)
	}
	for name, rows := range rows58(t, db, false) {
		if !slices.Equal(rows, want[name]) {
			t.Errorf("%s rows %v want %v", name, rows, want[name])
		}
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings58(t, db, `SELECT json_array(user_version,foreign_keys,(SELECT count(*) FROM pragma_foreign_key_check),(SELECT count(*) FROM active_feed_posts WHERE post_id='intro-welcome')) FROM pragma_user_version,pragma_foreign_keys`); !slices.Equal(got, []string{"[59,1,0,0]"}) {
		t.Fatal(got)
	}
	if _, err := db.Pool.ExecContext(ctx, "INSERT INTO sessions(session_id) VALUES('gone')"); err == nil {
		t.Fatal("deletion trigger lost")
	}
	if got := strings58(t, db, `SELECT json_array(
 (SELECT count(*) FROM sessions WHERE session_id='gone' AND deleted_at IS NOT NULL),
 (SELECT count(*) FROM active_sessions WHERE session_id='gone'),
 (SELECT revision FROM goals WHERE goal_id='gone-goal' AND source='assistant_tracking' AND deleted_at IS NOT NULL),
 (SELECT count(*) FROM active_goals WHERE goal_id='gone-goal'),
 (SELECT count(*) FROM messages WHERE message_id='withdrawn' AND deleted_at IS NOT NULL),
 (SELECT count(*) FROM activity_events WHERE payload_json->>'kind'='session.deleted'))`); !slices.Equal(got, []string{"[1,0,7,0,1,0]"}) {
		t.Fatal(got)
	}
	if _, err := db.Pool.ExecContext(ctx, "INSERT INTO job_run_limits VALUES('unknown',1)"); err == nil {
		t.Fatal("foreign key disabled")
	}
	execFixture(t, db, "INSERT INTO context_items(agent_id,event_seq,kind) VALUES('a',10,'system')")
	if got := strings58(t, db, "SELECT context_item_seq FROM context_items WHERE event_seq=10"); got[0] != "1296" {
		t.Fatal(got)
	}
}

func TestUpgrade58RefusesDataLoss(t *testing.T) {
	db := version57(t)
	before := structure58(t, db)
	for _, col := range strings.Fields(`static_frame_paths_json video_variants_json dark_video_variants_json video_variant_repair_json dark_video_variant_repair_json
 image_variant_assets_json avatar_asset_repair_json choreography_profile_json finalization_id advanced_avatar_variants_json avatar_visual_metadata_json is_backfill`) {
		t.Run(col, func(t *testing.T) {
			table, other := "avatar_state", `'[1]'`
			if col == "is_backfill" {
				table, other = "approval_summaries", "1"
			}
			orig := strings58(t, db, "SELECT quote("+col+") FROM "+table)[0]
			update := "UPDATE " + table + " SET " + col + "="
			execFixture(t, db, update+other)
			defer execFixture(t, db, update+orig)
			if err := db.Migrate(t.Context()); err == nil || !strings.Contains(err.Error(), table+"."+col) {
				t.Fatalf("expected refusal for %s, got %v", col, err)
			}
			if got := strings58(t, db, "SELECT quote("+col+") FROM "+table); got[0] != other {
				t.Fatal("lost value", got)
			}
		})
	}
	checkStructure58(t, db, before)
}

func TestUpgrade58RollsBackRebuilds(t *testing.T) {
	db := version57(t)
	execFixture(t, db, `CREATE TRIGGER abort_conversion BEFORE DELETE ON session_resources
 BEGIN SELECT RAISE(ABORT,'injected migration failure'); END;`)
	before := structure58(t, db)
	rows := rows58(t, db, true)
	if err := db.Migrate(t.Context()); err == nil || !strings.Contains(err.Error(), "injected migration failure") {
		t.Fatal(err)
	}
	checkStructure58(t, db, before)
	if !reflect.DeepEqual(rows, rows58(t, db, true)) {
		t.Fatal("data or sequences changed")
	}
	status := strings58(t, db, `SELECT json_array(user_version,foreign_keys,(SELECT kind FROM session_resources WHERE resource_id='watch-id'),(SELECT title FROM job_inputs WHERE job_id='one')) FROM pragma_user_version,pragma_foreign_keys`)
	if status[0] != `[57,1,"hook","预定任务"]` {
		t.Fatal(status)
	}
	execFixture(t, db, `DROP TRIGGER abort_conversion;
 CREATE INDEX extra_jobs_by_summary ON job_inputs(summary);
 CREATE TRIGGER protect_avatar BEFORE DELETE ON avatar_state BEGIN SELECT RAISE(ABORT,'protected'); END;`)
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.ExecContext(t.Context(), "DELETE FROM avatar_state"); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatal(err)
	}
	if got := strings58(t, db, "SELECT count(*) FROM job_inputs INDEXED BY extra_jobs_by_summary"); got[0] != "2" {
		t.Fatal(got)
	}
}
