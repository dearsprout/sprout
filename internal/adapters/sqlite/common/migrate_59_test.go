package common

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Reuse unchanged DDL, freezing every definition replaced by the next step.
func schema58(t *testing.T) string {
	t.Helper()
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	schema := read("schema.sql")
	defs := regexp.MustCompile(`(?ms)^CREATE TABLE "([^"]+)" \(.*?^\);`).FindAllStringSubmatch(read("testdata/schema58.sql"), -1)
	if len(defs) != 8 {
		t.Fatal("incomplete schema 58 fixture")
	}
	for _, def := range defs {
		stmt := regexp.MustCompile(`(?ms)^CREATE TABLE "` + def[1] + `" \(.*?^\);`)
		schema = stmt.ReplaceAllString(schema, "") + "\n" + def[0] + "\n"
	}
	return schema
}

func version58(t *testing.T) *DB {
	t.Helper()
	db := migrationDB(t)
	execFixture(t, db, schema58(t))
	for _, file := range []string{"objects.sql", "visibility.sql", "seed.sql"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		execFixture(t, db, string(data))
	}
	execFixture(t, db, `PRAGMA user_version=58;
    INSERT INTO sessions(session_id) VALUES('main');
    INSERT INTO sessions(session_id,deleted_at) VALUES('gone',utc_now());
    INSERT INTO agents(agent_id,status) VALUES('root:main','ready');
    INSERT INTO work_requests(request_id,root_request_id,request_origin,transcript_surface,root_work_kind) VALUES('work','work','local','main_chat','chat');
    INSERT INTO work_items(work_id,request_id,session_id,root_session_id,agent_id,kind,status,preemptibility,source) VALUES('work','work','main','main','root:main','chat','queued','cooperative','local');
    INSERT INTO work_submissions(work_id,acceptance_seq,agent_id,conversation_generation,kind,routing_scope,status,submission_json) VALUES('work',1,'root:main',1,'chat','session','accepted','{}');
    INSERT INTO work_executions(work_id) VALUES('work');
    INSERT INTO prompt_snapshots(snapshot_id,manifest_json) VALUES(lower(hex(zeroblob(32))),'{}');
    INSERT INTO work_prompt_bindings VALUES('work',lower(hex(zeroblob(32))));
    INSERT INTO chat_events(event_seq,kind,event_name,transcript_surface,visibility,source) VALUES(6,'tool_call','start','main_chat','internal','fixture');
    INSERT INTO jobs(job_id,is_enabled,schedule_kind,schedule_expression) VALUES('one',0,'once','later');
    INSERT INTO voice_transcripts(call_id,session_id,context_json) VALUES('call','main','{}');
    INSERT INTO voice_tasks(call_id,tool_call_id,task,work_id) VALUES('call','string-id','test','work');
    INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,category,scope_id,expires_at)
        VALUES('approval','main','work','k',hex(zeroblob(32)),'process.exec','local','check','exec','exec',utc_now());`)
	execFixture(t, db, `
 UPDATE chat_events SET request_id='work' WHERE event_seq=6;
 UPDATE sqlite_sequence SET seq=9876 WHERE name='chat_events';
 INSERT INTO job_runs(job_run_id,job_id,request_id,scheduled_at,status) VALUES('run','one','work',utc_now(),'running');
 UPDATE work_items SET status='running',lease_owner_id='owner',phase='execute',metadata_json='{"modelOutput":{"text":"live"}}' WHERE work_id='work';
 UPDATE work_submissions SET status='attached' WHERE work_id='work';
 UPDATE work_executions SET generation=5,lease_expires_at='2030-01-01',checkpoint_json='{"version":11}' WHERE work_id='work';
 INSERT INTO work_requests(request_id,root_request_id,parent_request_id,request_origin,transcript_surface,root_work_kind)
 VALUES('child','work','work','local','subagent','subagent'),('waiting','work',NULL,'local','main_chat','chat'),
 ('queued','work',NULL,'local','main_chat','chat'),('deleted','deleted',NULL,'local','main_chat','chat');
 INSERT INTO agents(agent_id,status) VALUES('child','ready'),('gone','ready');
 INSERT INTO work_items(rowid,work_id,request_id,root_work_id,parent_work_id,agent_id,session_id,root_session_id,kind,status,phase,preemptibility,source)
 SELECT 90+rowid,request_id,request_id,coalesce(parent_request_id,request_id),parent_request_id,
 CASE request_id WHEN 'deleted' THEN 'gone' WHEN 'child' THEN 'child' ELSE 'root:main' END,
 iif(request_id='deleted','gone','main'),iif(request_id='deleted','gone','main'),root_work_kind,
 CASE request_id WHEN 'child' THEN 'completed' WHEN 'deleted' THEN 'cancelled' ELSE 'queued' END,
 iif(request_id IN ('child','deleted'),'terminal','admission'),'cooperative','local' FROM work_requests WHERE request_id<>'work';
 UPDATE work_items SET terminalized_at='2025-01-01' WHERE phase='terminal';
 INSERT INTO work_submissions(work_id,agent_id,acceptance_seq,kind,conversation_generation,routing_scope,status,submission_json)
 SELECT work_id,agent_id,rowid,kind,1,'session',iif(work_id='waiting','attached',status),metadata_json FROM work_items WHERE work_id<>'work';
 INSERT INTO work_prompt_bindings SELECT work_id,lower(hex(zeroblob(32))) FROM work_items WHERE work_id<>'work';
 INSERT INTO work_executions(work_id) SELECT work_id FROM work_items WHERE work_id<>'work';
 UPDATE work_submissions SET submission_json=json_set(submission_json,'$.inheritedSources','["b"]') WHERE work_id='child';
 UPDATE work_items SET metadata_json=json_set(metadata_json,'$.inheritedSources','["a","b"]') WHERE work_id='child';
 UPDATE work_submissions SET submission_json='{"inheritedContext":"admitted","searchSetupOffer":true}' WHERE work_id='deleted';
 UPDATE work_items SET metadata_json='{"inheritedContext":"used","browserSearchesUsed":2}' WHERE work_id='deleted';
 UPDATE approvals SET work_id='waiting' WHERE approval_id='approval';
 UPDATE work_executions SET approval_id='approval',approval_expires_at='2030-01-01' WHERE work_id='waiting';`)
	return db
}

func TestUpgrade58To59(t *testing.T) {
	db := version58(t)
	fresh := migrationDB(t)
	if err := fresh.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	const projection = `SELECT json_array(w.rowid,w.work_id,w.root_work_id,w.parent_work_id,w.session_id,w.agent_id,
 acceptance_seq,snapshot_id,w.kind,w.status,w.phase,w.priority,w.lease_owner_id,w.metadata_json,w.terminal_reason,
 w.terminal_detail,w.created_at,w.updated_at,w.terminalized_at,x.rowid,x.generation,x.lease_expires_at,
 x.checkpoint_json,x.approval_id,x.approval_expires_at,v.call_id) FROM work_items w JOIN work_executions x USING(work_id)
 LEFT JOIN voice_tasks v USING(work_id) `
	const order = " ORDER BY w.rowid"
	before := strings58(t, db, projection+"JOIN work_submissions s USING(work_id) JOIN work_prompt_bindings b USING(work_id)"+order)
	if len(before) != 5 {
		t.Fatal(before)
	}
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkStructure58(t, db, structure58(t, fresh))
	if got := strings58(t, db, projection+order); !slices.Equal(before, got) {
		t.Fatalf("changed work: %v vs %v", before, got)
	}
	if got := strings58(t, db, `SELECT json_array(user_version,(SELECT count(*) FROM active_work_items),
 (SELECT seq FROM sqlite_sequence WHERE name='chat_events'),(SELECT request_id FROM chat_events WHERE event_seq=6),
 (SELECT request_id FROM job_runs WHERE job_run_id='run'),(SELECT count(*) FROM pragma_foreign_key_check)) FROM pragma_user_version`); got[0] != `[59,4,9876,"work","work",0]` {
		t.Fatal(got)
	}
	if _, err := db.Pool.Exec("UPDATE chat_events SET request_id='missing' WHERE event_seq=6"); err == nil {
		t.Fatal("event without a task")
	}
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestUpgrade59Assertions(t *testing.T) {
	for _, tc := range []struct{ sql, field string }{
		{"DELETE FROM work_prompt_bindings WHERE work_id='deleted'", "work_prompt_bindings.work_id"},
		{"DELETE FROM work_submissions WHERE work_id='child'", "work_submissions.work_id"},
		{"DELETE FROM work_executions WHERE work_id='queued'", "work_executions.work_id"},
		{"UPDATE work_items SET request_id='work' WHERE work_id='queued'", "work_items.request_id"},
		{"INSERT INTO work_requests(request_id,request_origin,transcript_surface,root_work_kind) VALUES('extra','local','main_chat','chat')", "work_requests.request_id"},
		{"UPDATE work_submissions SET kind='other' WHERE work_id='queued'", "work_submissions.kind"},
		{"UPDATE work_submissions SET agent_id='gone' WHERE work_id='queued'", "work_submissions.agent_id"},
		{"UPDATE work_submissions SET status='failed' WHERE work_id='child'", "work_submissions.status"},
		{`UPDATE work_items SET metadata_json=json_set(metadata_json,'$.inheritedSources','["a"]') WHERE work_id='child'`, "inheritedSources"},
		{"UPDATE work_items SET transcript_surface='main_chat' WHERE work_id='queued'", "work_items.transcript_surface"},
		{"UPDATE work_items SET request_origin='x' WHERE work_id='queued'", "work_items.request_origin"},
		{`UPDATE work_submissions SET submission_json='{"inheritedContext":"lost"}' WHERE work_id='child'`, "work_submissions.submission_json"},
		{`UPDATE work_items SET metadata_json='{"inheritedContext":"used"}' WHERE work_id='queued';
 UPDATE work_submissions SET submission_json='{"inheritedContext":"admitted"}' WHERE work_id='queued'`, "work_items.metadata_json"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			db := version58(t)
			execFixture(t, db, tc.sql)
			before := structure58(t, db)
			if err := db.Migrate(t.Context()); err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), "1 行") {
				t.Fatalf("expected %s: %v", tc.field, err)
			}
			checkStructure58(t, db, before)
			if got := strings58(t, db, "PRAGMA user_version"); got[0] != "58" {
				t.Fatal(got)
			}
		})
	}
}

func TestUpgrade59RollbackRetry(t *testing.T) {
	for _, from57 := range []bool{true, false} {
		var db *DB
		if from57 {
			db = version57(t)
		} else {
			db = version58(t)
		}
		execFixture(t, db, "CREATE TABLE new_job_runs(blocked TEXT)")
		before := structure58(t, db)
		version := strings58(t, db, "PRAGMA user_version")
		seq := strings58(t, db, "SELECT json_array(rowid,name,seq) FROM sqlite_sequence ORDER BY rowid")
		if err := db.Migrate(t.Context()); err == nil || !strings.Contains(err.Error(), "new_job_runs") {
			t.Fatal(err)
		}
		checkStructure58(t, db, before)
		if !slices.Equal(version, strings58(t, db, "PRAGMA user_version")) || !slices.Equal(seq, strings58(t, db, "SELECT json_array(rowid,name,seq) FROM sqlite_sequence ORDER BY rowid")) {
			t.Fatal("rollback changed version or sequence")
		}
		execFixture(t, db, "DROP TABLE new_job_runs")
		if err := db.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
