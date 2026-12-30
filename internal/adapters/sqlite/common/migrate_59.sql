-- Preserve the high-water mark even if the last event has been removed.
CREATE TEMP TABLE event_sequence59 AS SELECT rowid AS id,seq FROM sqlite_sequence WHERE name='chat_events';

CREATE TABLE "new_agents" (
  "agent_id" TEXT NOT NULL,
  "session_id" TEXT,
  "kind" TEXT NOT NULL DEFAULT ('root'),
  "parent_agent_id" TEXT,
  "root_session_id" TEXT,
  "model_id" TEXT NOT NULL DEFAULT (''),
  "status" TEXT NOT NULL,
  "depth" INTEGER NOT NULL DEFAULT (0),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (agent_id)
);
INSERT INTO new_agents(rowid,agent_id,session_id,kind,parent_agent_id,root_session_id,model_id,status,depth,created_at,updated_at)
 SELECT rowid,agent_id,session_id,kind,parent_agent_id,root_session_id,model_id,status,depth,created_at,updated_at FROM agents;
DROP TABLE agents;
ALTER TABLE new_agents RENAME TO agents;

CREATE TABLE "new_sessions" (
  "session_id" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "archived_at" DATETIME,
  deleted_at DATETIME,
  PRIMARY KEY (session_id)
);
INSERT INTO new_sessions(rowid,session_id,created_at,updated_at,archived_at,deleted_at)
 SELECT rowid,session_id,created_at,updated_at,archived_at,deleted_at FROM sessions;
DROP TABLE sessions;
ALTER TABLE new_sessions RENAME TO sessions;

CREATE TABLE "new_chat_events" (
  "event_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "event_id" TEXT NOT NULL DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  "kind" TEXT NOT NULL CHECK ("kind" IN ('message','work','tool_call','tool_output','status','stream')),
  "event_name" TEXT NOT NULL,
  "request_id" TEXT,
  "transcript_surface" TEXT NOT NULL CHECK ("transcript_surface" IN ('main_chat','subagent','background')),
  "visibility" TEXT NOT NULL CHECK ("visibility" IN ('internal','visible','public','hidden')),
  "source" TEXT NOT NULL,
  "role" TEXT CHECK ("role" IN ('system','developer','user','assistant','tool')),
  "message_id" TEXT,
  "agent_id" TEXT,
  "is_display_text_ready" INTEGER NOT NULL DEFAULT (true) CHECK (is_display_text_ready IN (0,1)),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "payload_json" TEXT,
  UNIQUE (event_id),
  FOREIGN KEY (request_id) REFERENCES work_items(work_id),
  CHECK (payload_json IS NULL OR json_valid(payload_json))
);
INSERT INTO new_chat_events(event_seq,event_id,kind,event_name,request_id,transcript_surface,visibility,source,role,message_id,agent_id,is_display_text_ready,created_at,payload_json)
 SELECT event_seq,event_id,kind,event_name,request_id,transcript_surface,visibility,source,role,message_id,agent_id,is_display_text_ready,created_at,payload_json FROM chat_events;
DROP TABLE chat_events;
ALTER TABLE new_chat_events RENAME TO chat_events;

CREATE TABLE "new_job_runs" (
  "job_run_id" TEXT NOT NULL,
  "job_id" TEXT NOT NULL,
  "request_id" TEXT,
  "scheduled_at" DATETIME NOT NULL,
  "trigger_kind" TEXT,
  "started_at" DATETIME,
  "finished_at" DATETIME,
  "status" TEXT NOT NULL CHECK ("status" IN ('pending','queued','running','succeeded','failed','cancelled','skipped')),
  "result_summary" TEXT,
  "error_text" TEXT,
  "attempt_count" INTEGER NOT NULL DEFAULT (1),
  "endpoint_expires_at" DATETIME,
  "next_attempt_at" DATETIME,
  "recovery_backoff_seconds" INTEGER NOT NULL DEFAULT (0),
  PRIMARY KEY (job_run_id),
  FOREIGN KEY (job_id) REFERENCES jobs(job_id),
  FOREIGN KEY (request_id) REFERENCES work_items(work_id)
);
INSERT INTO new_job_runs(rowid,job_run_id,job_id,request_id,scheduled_at,trigger_kind,started_at,finished_at,status,result_summary,error_text,attempt_count,endpoint_expires_at,next_attempt_at,recovery_backoff_seconds)
 SELECT rowid,job_run_id,job_id,request_id,scheduled_at,trigger_kind,started_at,finished_at,status,result_summary,error_text,attempt_count,endpoint_expires_at,next_attempt_at,recovery_backoff_seconds FROM job_runs;
DROP TABLE job_runs;
ALTER TABLE new_job_runs RENAME TO job_runs;

CREATE TABLE "new_work_items" (
  "work_id" TEXT NOT NULL,
  "root_work_id" TEXT,
  "parent_work_id" TEXT,
  "session_id" TEXT,
  "agent_id" TEXT NOT NULL,
  "acceptance_seq" INTEGER NOT NULL,
  "snapshot_id" TEXT,
  "kind" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "phase" TEXT,
  "priority" INTEGER NOT NULL DEFAULT (0),
  "lease_owner_id" TEXT,
  "metadata_json" TEXT NOT NULL DEFAULT ('{}'),
  "terminal_reason" TEXT,
  "terminal_detail" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "terminalized_at" DATETIME,
  PRIMARY KEY (work_id),
  UNIQUE (agent_id, acceptance_seq),
  FOREIGN KEY (agent_id) REFERENCES agents(agent_id),
  FOREIGN KEY (snapshot_id) REFERENCES prompt_snapshots(snapshot_id),
  CHECK (snapshot_id IS NULL OR (typeof(snapshot_id)='text' AND length(snapshot_id)=64 AND snapshot_id NOT GLOB '*[^0-9a-f]*')),
  FOREIGN KEY (parent_work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (root_work_id) REFERENCES work_items(work_id),
  CHECK (metadata_json IS NULL OR json_valid(metadata_json))
);
INSERT INTO new_work_items(rowid,work_id,root_work_id,parent_work_id,session_id,agent_id,acceptance_seq,snapshot_id,kind,status,phase,priority,lease_owner_id,metadata_json,terminal_reason,terminal_detail,created_at,updated_at,terminalized_at)
 SELECT w.rowid,w.work_id,w.root_work_id,w.parent_work_id,w.session_id,w.agent_id,s.acceptance_seq,b.snapshot_id,w.kind,w.status,w.phase,w.priority,w.lease_owner_id,w.metadata_json,w.terminal_reason,w.terminal_detail,w.created_at,w.updated_at,w.terminalized_at
 FROM work_items w JOIN work_submissions s USING(work_id) JOIN work_prompt_bindings b USING(work_id);
DROP TABLE work_items;
ALTER TABLE new_work_items RENAME TO work_items;

DELETE FROM sqlite_sequence WHERE name='chat_events';
INSERT INTO sqlite_sequence(rowid,name,seq) SELECT id,'chat_events',seq FROM event_sequence59;
DROP TABLE event_sequence59;
DROP TABLE work_prompt_bindings;
DROP TABLE work_submissions;
DROP TABLE work_requests;
