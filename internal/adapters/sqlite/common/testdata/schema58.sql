CREATE TABLE "work_requests" (
  "request_id" TEXT NOT NULL,
  "root_request_id" TEXT,
  "parent_request_id" TEXT,
  "request_origin" TEXT NOT NULL,
  "transcript_surface" TEXT NOT NULL CHECK ("transcript_surface" IN ('main_chat','subagent','background')),
  "root_work_kind" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (request_id),
  FOREIGN KEY (parent_request_id) REFERENCES work_requests(request_id),
  FOREIGN KEY (root_request_id) REFERENCES work_requests(request_id)
);

CREATE TABLE "work_prompt_bindings" (
  work_id TEXT PRIMARY KEY REFERENCES work_items(work_id) ON DELETE CASCADE,
  snapshot_id TEXT NOT NULL REFERENCES prompt_snapshots(snapshot_id),
  CHECK (snapshot_id IS NULL OR (typeof(snapshot_id)='text' AND length(snapshot_id)=64 AND snapshot_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "work_submissions" (
  "work_id" TEXT NOT NULL,
  "acceptance_seq" INTEGER NOT NULL,
  "agent_id" TEXT NOT NULL,
  "conversation_generation" INTEGER NOT NULL,
  "kind" TEXT NOT NULL,
  "routing_scope" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "submission_json" TEXT NOT NULL,
  "accepted_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "attached_at" DATETIME,
  "terminalized_at" DATETIME,
  PRIMARY KEY (work_id),
  UNIQUE (agent_id, conversation_generation, acceptance_seq),
  FOREIGN KEY (agent_id) REFERENCES agents(agent_id),
  CHECK (submission_json IS NULL OR json_valid(submission_json))
);

CREATE TABLE "agents" (
  "agent_id" TEXT NOT NULL,
  "session_id" TEXT,
  "kind" TEXT NOT NULL DEFAULT ('root'),
  "parent_agent_id" TEXT,
  "root_session_id" TEXT,
  "request_id" TEXT,
  "model_id" TEXT NOT NULL DEFAULT (''),
  "status" TEXT NOT NULL,
  "depth" INTEGER NOT NULL DEFAULT (0),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (agent_id),
  FOREIGN KEY (request_id) REFERENCES work_requests(request_id)
);

CREATE TABLE "sessions" (
  "session_id" TEXT NOT NULL,
  "root_request_id" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "archived_at" DATETIME,
  deleted_at DATETIME,
  PRIMARY KEY (session_id),
  FOREIGN KEY (root_request_id) REFERENCES work_requests(request_id)
);

CREATE TABLE "chat_events" (
  "event_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "event_id" TEXT NOT NULL DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  "kind" TEXT NOT NULL CHECK ("kind" IN ('message','work','tool_call','tool_output','status','stream')),
  "event_name" TEXT NOT NULL,
  "request_id" TEXT,
  "root_request_id" TEXT,
  "parent_request_id" TEXT,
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
  FOREIGN KEY (parent_request_id) REFERENCES work_requests(request_id),
  FOREIGN KEY (request_id) REFERENCES work_requests(request_id),
  FOREIGN KEY (root_request_id) REFERENCES work_requests(request_id),
  CHECK (payload_json IS NULL OR json_valid(payload_json))
);

CREATE TABLE "job_runs" (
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
  FOREIGN KEY (request_id) REFERENCES work_requests(request_id)
);

CREATE TABLE "work_items" (
  "work_id" TEXT NOT NULL,
  "root_work_id" TEXT,
  "parent_work_id" TEXT,
  "request_id" TEXT,
  "root_session_id" TEXT,
  "session_id" TEXT,
  "agent_id" TEXT,
  "source" TEXT,
  "request_origin" TEXT,
  "kind" TEXT NOT NULL,
  "transcript_surface" TEXT,
  "status" TEXT NOT NULL,
  "phase" TEXT,
  "priority" INTEGER NOT NULL DEFAULT (0),
  "preemptibility" TEXT NOT NULL,
  "heartbeat_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "lease_owner_id" TEXT,
  "metadata_json" TEXT NOT NULL DEFAULT ('{}'),
  "terminal_reason" TEXT,
  "terminal_detail" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "terminalized_at" DATETIME,
  PRIMARY KEY (work_id),
  FOREIGN KEY (parent_work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (request_id) REFERENCES work_requests(request_id),
  FOREIGN KEY (root_work_id) REFERENCES work_items(work_id),
  CHECK (metadata_json IS NULL OR json_valid(metadata_json))
);
