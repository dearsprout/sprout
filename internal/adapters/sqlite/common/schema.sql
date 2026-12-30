CREATE TABLE "agents" (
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

CREATE TABLE "context_items" (
  "context_item_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "agent_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "kind" TEXT NOT NULL CHECK ("kind" IN ('message','tool_call','tool_output','summary','context','system')),
  "message_id" TEXT,
  "tool_call_seq" INTEGER,
  "tool_output_seq" INTEGER,
  "role" TEXT CHECK ("role" IN ('system','developer','user','assistant','tool')),
  "tool_execution_id" TEXT,
  "tool_name" TEXT,
  "is_successful" INTEGER CHECK (is_successful IN (0,1)),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  UNIQUE (agent_id, event_seq),
  FOREIGN KEY (message_id) REFERENCES messages(message_id),
  FOREIGN KEY (tool_call_seq) REFERENCES tool_calls(tool_call_seq),
  FOREIGN KEY (tool_output_seq) REFERENCES tool_outputs(tool_output_seq),
  CHECK (tool_execution_id IS NULL OR (typeof(tool_execution_id)='text' AND length(tool_execution_id)=64 AND tool_execution_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "restart_checkpoints" (
  "agent_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "payload_json" TEXT,
  "created_at" DATETIME NOT NULL,
  "updated_at" DATETIME NOT NULL,
  "recovery_kind" TEXT,
  "work_id" TEXT,
  PRIMARY KEY (agent_id),
  CHECK (payload_json IS NULL OR json_valid(payload_json))
);

CREATE TABLE "sessions" (
  "session_id" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "archived_at" DATETIME,
  deleted_at DATETIME,
  PRIMARY KEY (session_id)
);

CREATE TABLE "assistant_settings" (
  "setting_id" TEXT NOT NULL,
  "settings_json" TEXT NOT NULL,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (setting_id),
  CHECK (settings_json IS NULL OR json_valid(settings_json))
);

CREATE TABLE "avatar_state" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "active_asset_stem" TEXT NOT NULL DEFAULT (''),
  "image_path" TEXT NOT NULL DEFAULT (''),
  "dark_image_path" TEXT,
  "chat_theme_color" TEXT,
  "chat_theme_color_override" TEXT,
  "revision" INTEGER NOT NULL DEFAULT (0),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "run_call_receipts" (
  run_id TEXT NOT NULL REFERENCES run_cursors(run_id) ON DELETE CASCADE,
  step_seq INTEGER NOT NULL,
  call_id TEXT NOT NULL,
  call_binding_sha256 TEXT NOT NULL,
  generation INTEGER NOT NULL,
  is_replayable INTEGER NOT NULL CHECK (is_replayable IN (0,1)),
  result_json TEXT CHECK(json_valid(result_json)),
  PRIMARY KEY(run_id,step_seq,call_id),
  CHECK (call_binding_sha256 IS NULL OR (typeof(call_binding_sha256)='text' AND length(call_binding_sha256)=64 AND call_binding_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "chat_events" (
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

CREATE TABLE "external_threads" (
  runtime_id TEXT NOT NULL,
  model_id TEXT NOT NULL,
  thread_id TEXT NOT NULL,
  session_id TEXT,
  run_id TEXT NOT NULL,
  is_bound INTEGER NOT NULL CHECK (is_bound IN (0,1)),
  checkpoint_json TEXT CHECK (checkpoint_json IS NULL OR json_valid(checkpoint_json)),
  updated_at DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (runtime_id,model_id,thread_id)
);

CREATE TABLE "messages" (
  "message_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "role" TEXT NOT NULL CHECK ("role" IN ('system','developer','user','assistant','tool')),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "body" TEXT,
  deleted_at DATETIME,
  PRIMARY KEY (message_id),
  UNIQUE (event_seq),
  FOREIGN KEY (event_seq) REFERENCES chat_events(event_seq)
);

CREATE TABLE "prompt_fragments" (
  fragment_id TEXT PRIMARY KEY NOT NULL CHECK(length(fragment_id)=64),
  body_json TEXT NOT NULL CHECK(json_valid(body_json) AND json_type(body_json)='text'),
  CHECK (fragment_id IS NULL OR (typeof(fragment_id)='text' AND length(fragment_id)=64 AND fragment_id NOT GLOB '*[^0-9a-f]*'))
) WITHOUT ROWID;

CREATE TABLE "prompt_snapshots" (
  snapshot_id TEXT PRIMARY KEY,
  manifest_json TEXT NOT NULL CHECK(json_valid(manifest_json)),
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK (snapshot_id IS NULL OR (typeof(snapshot_id)='text' AND length(snapshot_id)=64 AND snapshot_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "run_cursors" (
  run_id TEXT PRIMARY KEY,
  work_id TEXT NOT NULL REFERENCES work_executions(work_id) ON DELETE CASCADE,
  item_seq INTEGER NOT NULL CHECK(item_seq>=0),
  cursor_json TEXT NOT NULL CHECK(json_valid(cursor_json))
);

CREATE TABLE "run_events" (
  event_seq INTEGER PRIMARY KEY REFERENCES chat_events(event_seq) ON DELETE CASCADE,
  work_id TEXT NOT NULL REFERENCES work_executions(work_id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL CHECK(json_valid(payload_json))
);

CREATE TABLE "run_inputs" (
  work_id TEXT NOT NULL REFERENCES work_executions(work_id) ON DELETE CASCADE,
  input_seq INTEGER NOT NULL,
  item_json TEXT NOT NULL CHECK(json_valid(item_json)),
  PRIMARY KEY(work_id,input_seq)
);

CREATE TABLE "run_items" (
  run_id TEXT NOT NULL REFERENCES run_cursors(run_id) ON DELETE CASCADE,
  item_seq INTEGER NOT NULL CHECK(item_seq>0),
  item_json TEXT NOT NULL CHECK(json_valid(item_json)),
  PRIMARY KEY(run_id,item_seq)
);

CREATE TABLE "tool_calls" (
  "tool_call_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "event_seq" INTEGER NOT NULL,
  "tool_execution_id" TEXT NOT NULL,
  "tool_name" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "raw_arguments" TEXT,
  UNIQUE (tool_execution_id),
  UNIQUE (event_seq),
  FOREIGN KEY (event_seq) REFERENCES chat_events(event_seq),
  CHECK (tool_execution_id IS NULL OR (typeof(tool_execution_id)='text' AND length(tool_execution_id)=64 AND tool_execution_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "tool_outputs" (
  "tool_output_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "event_seq" INTEGER NOT NULL,
  "tool_execution_id" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "output_text" TEXT,
  "error_text" TEXT,
  UNIQUE (event_seq),
  FOREIGN KEY (event_seq) REFERENCES chat_events(event_seq),
  CHECK (tool_execution_id IS NULL OR (typeof(tool_execution_id)='text' AND length(tool_execution_id)=64 AND tool_execution_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "work_items" (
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

CREATE TABLE "deliveries" (
  "delivery_id" TEXT NOT NULL,
  "job_id" TEXT NOT NULL,
  "source_run_id" TEXT NOT NULL,
  "payload_json" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "attempt_count" INTEGER NOT NULL DEFAULT (0),
  "next_attempt_at" DATETIME NOT NULL,
  "last_error" TEXT,
  "created_at" DATETIME NOT NULL,
  "updated_at" DATETIME NOT NULL,
  "delivered_at" DATETIME,
  PRIMARY KEY (delivery_id),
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
  FOREIGN KEY (request_id) REFERENCES work_items(work_id)
);

CREATE TABLE "jobs" (
  "job_id" TEXT NOT NULL,
  "schedule_kind" TEXT NOT NULL,
  "is_enabled" INTEGER NOT NULL DEFAULT (true) CHECK (is_enabled IN (0,1)),
  "schedule_expression" TEXT NOT NULL,
  "time_zone" TEXT NOT NULL DEFAULT ('UTC'),
  "next_run_at" DATETIME,
  "last_run_at" DATETIME,
  "last_success_at" DATETIME,
  "last_status" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (job_id)
);

CREATE TABLE "activity_actions" (
  "action_id" TEXT NOT NULL,
  "thread_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "position" INTEGER NOT NULL,
  "action_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "presentation_json" TEXT NOT NULL CHECK ("presentation_json" IS NULL OR json_valid("presentation_json")),
  "report" TEXT NOT NULL,
  "source_sha256" TEXT NOT NULL,
  "change_event_seq" INTEGER NOT NULL DEFAULT (0),
  summary_status TEXT NOT NULL DEFAULT 'fixed' CHECK(summary_status IN ('fixed','pending','written','fallback')),
  UNIQUE (action_id),
  UNIQUE (thread_id, position),
  FOREIGN KEY (thread_id) REFERENCES activity_threads(thread_id) ON DELETE CASCADE,
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  CHECK (source_sha256 IS NULL OR (typeof(source_sha256)='text' AND length(source_sha256)=64 AND source_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "activity_events" (
  event_seq INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT REFERENCES sessions(session_id) ON DELETE CASCADE,
  thread_id TEXT REFERENCES activity_threads(thread_id) ON DELETE CASCADE,
  payload_json TEXT NOT NULL CHECK(json_valid(payload_json)),
  expired_approval_id TEXT,
  CHECK(session_id IS NOT NULL OR (thread_id IS NULL AND payload_json->>'kind' IS 'session.deleted'))
);

CREATE TABLE "activity_monitor_tasks" (
  work_id TEXT NOT NULL PRIMARY KEY REFERENCES work_items(work_id) ON DELETE CASCADE,
  is_dirty INTEGER NOT NULL DEFAULT 1 CHECK (is_dirty IN (0,1)),
  phase TEXT NOT NULL DEFAULT '',
  header_phase TEXT NOT NULL DEFAULT '',
  has_header INTEGER NOT NULL DEFAULT 0 CHECK (has_header IN (0,1)),
  is_finish_pending INTEGER NOT NULL DEFAULT 0 CHECK (is_finish_pending IN (0,1)),
  request TEXT NOT NULL DEFAULT '',
  result TEXT NOT NULL DEFAULT '',
  lease_token TEXT,
  lease_expires_at DATETIME,
  queued_at DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "activity_sections" (
  "thread_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "presentation_json" TEXT NOT NULL CHECK ("presentation_json" IS NULL OR json_valid("presentation_json")),
  PRIMARY KEY (thread_id, work_id),
  FOREIGN KEY (thread_id) REFERENCES activity_threads(thread_id) ON DELETE CASCADE,
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE
);

CREATE TABLE "activity_threads" (
  "thread_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "presentation_json" TEXT NOT NULL CHECK ("presentation_json" IS NULL OR json_valid("presentation_json")),
  "change_event_seq" INTEGER NOT NULL DEFAULT (0),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (thread_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  FOREIGN KEY (thread_id) REFERENCES work_items(work_id) ON DELETE CASCADE
);

CREATE TABLE "alarm_commands" (
  "command_id" TEXT NOT NULL DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  "alarm_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "kind" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "expires_at" DATETIME NOT NULL,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "expected_fire_at" DATETIME,
  PRIMARY KEY (command_id),
  UNIQUE (alarm_id, revision),
  FOREIGN KEY (alarm_id) REFERENCES alarms(alarm_id),
  CHECK ((revision > 0)),
  CHECK ((kind IN ('create', 'cancel'))),
  CHECK ((status IN ('submitted', 'received', 'awaitingAuthorization', 'scheduled', 'cancelled', 'denied', 'unsupported', 'failed', 'expired', 'unknown'))),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id)
);

CREATE TABLE "alarm_effects" (
  "effect_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "request_key" TEXT NOT NULL,
  "command_id" TEXT NOT NULL,
  PRIMARY KEY (effect_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (command_id) REFERENCES alarm_commands(command_id)
);

CREATE TABLE "alarms" (
  "alarm_id" TEXT NOT NULL DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  "installation_id" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "schedule_json" TEXT NOT NULL CHECK ("schedule_json" IS NULL OR json_valid("schedule_json")),
  "revision" INTEGER NOT NULL DEFAULT (1),
  CHECK ((revision > 0)),
  PRIMARY KEY (alarm_id),
  FOREIGN KEY (installation_id) REFERENCES ios_installations(installation_id)
);

CREATE TABLE "approval_summaries" (
  approval_id TEXT PRIMARY KEY NOT NULL REFERENCES approvals(approval_id) ON DELETE CASCADE,
  attempt_count INTEGER NOT NULL DEFAULT 0,
  lease_token TEXT,
  lease_expires_at DATETIME
);

CREATE TABLE "approvals" (
  "approval_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "action_key" TEXT NOT NULL,
  "action_sha256" TEXT NOT NULL,
  "action_name" TEXT NOT NULL,
  "origin" TEXT NOT NULL,
  "summary" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "expires_at" DATETIME NOT NULL,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "decision" TEXT,
  "decided_at" DATETIME,
  "consumed_at" DATETIME,
  "dispatch_expires_at" DATETIME,
  "category" TEXT NOT NULL DEFAULT ('websites'),
  "scope_id" TEXT NOT NULL DEFAULT (''),
  "website_origin" TEXT GENERATED ALWAYS AS (
CASE
    WHEN (category = 'websites') THEN origin
    ELSE NULL
END) STORED,
  "is_superseded_by_work_input" INTEGER NOT NULL DEFAULT (false) CHECK (is_superseded_by_work_input IN (0,1)),
  title TEXT,
  explanation TEXT,
  CHECK ((octet_length(action_sha256) = 64)),
  CHECK ((status IN ('pending', 'approved', 'denied', 'expired', 'consumed', 'revoked'))),
  CHECK ((revision > 0)),
  PRIMARY KEY (approval_id),
  UNIQUE (work_id, action_key),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  CHECK ((decision IN ('allow_once', 'deny', 'allow_for_this_task', 'allow_all_web_access_for_this_task', 'allow_always'))),
  CHECK ((category IN ('websites', 'connectors', 'exec', 'instance'))),
  CHECK ((((category = 'websites') AND (scope_id = '')) OR ((category = 'exec') AND (scope_id = 'exec') AND (action_name IN ('process.exec','watcher.create','watcher.update','watcher.dry_run')) AND (decision IS NULL OR decision IN ('allow_once','deny'))) OR ((category='instance') AND (action_name IN ('sprout.set_config','sprout.restart','sprout.apply_update','permission.preapprove','setup.set_model','setup.install','setup.set_https')) AND origin='local' AND scope_id=action_name AND (decision IS NULL OR decision IN ('allow_once','deny'))) OR ((category = 'connectors') AND (scope_id REGEXP '^[0-9a-f]{32}$')))),
  FOREIGN KEY (website_origin) REFERENCES permission_sites(origin),
  CHECK (action_sha256 IS NULL OR (typeof(action_sha256)='text' AND length(action_sha256)=64 AND action_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "artifact_writes" (
  "write_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "effect_id" TEXT NOT NULL,
  "request_sha256" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "artifact_id" TEXT NOT NULL,
  UNIQUE (effect_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (session_id, artifact_id) REFERENCES artifacts(session_id, artifact_id),
  CHECK (request_sha256 IS NULL OR (typeof(request_sha256)='text' AND length(request_sha256)=64 AND request_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "artifacts" (
  "session_id" TEXT NOT NULL,
  "artifact_id" TEXT NOT NULL,
  "path" TEXT NOT NULL,
  "media_type" TEXT NOT NULL,
  "content_bytes" INTEGER NOT NULL,
  "modified_at" DATETIME,
  "deleted_at" DATETIME,
  "thumbnail" BLOB,
  "content_sha256" TEXT,
  "duration_ms" INTEGER NOT NULL DEFAULT 0,
  "width" INTEGER NOT NULL DEFAULT 0,
  "height" INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (session_id, artifact_id),
  CHECK ((content_bytes >= 0)),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  CHECK (media_type <> ''),
  CHECK (content_sha256 IS NULL OR octet_length(content_sha256) = 64),
  CHECK (deleted_at IS NOT NULL OR content_sha256 IS NOT NULL OR media_type IN ('text/plain','text/markdown')),
  CHECK (thumbnail IS NULL OR (deleted_at IS NULL AND media_type IN ('image/png','image/jpeg','video/mp4'))),
  CHECK (content_sha256 IS NULL OR (typeof(content_sha256)='text' AND length(content_sha256)=64 AND content_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "mailbox_settings" (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  settings_json TEXT NOT NULL CHECK(json_valid(settings_json)),
  credential_key TEXT NOT NULL,
  settings_token TEXT NOT NULL,
  status TEXT NOT NULL,
  delivery_status TEXT NOT NULL DEFAULT '',
  error_code TEXT NOT NULL DEFAULT '',
  uid_validity INTEGER NOT NULL CHECK(uid_validity>0),
  next_uid INTEGER NOT NULL CHECK(next_uid>0),
  synced_at DATETIME
);

CREATE TABLE "avatar_candidates" (
  candidate_seq INTEGER PRIMARY KEY AUTOINCREMENT,
  candidate_id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL,
  effect_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  user_request TEXT NOT NULL,
  species TEXT NOT NULL,
  has_limbs INTEGER NOT NULL CHECK (has_limbs IN (0,1)),
  prompt TEXT NOT NULL,
  title TEXT NOT NULL,
  summary TEXT NOT NULL,
  inspection_status TEXT NOT NULL CHECK(inspection_status IN ('passed','unchecked','fallback')),
  artifact_id TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  UNIQUE(effect_id,position),
  FOREIGN KEY(session_id,artifact_id) REFERENCES artifacts(session_id,artifact_id) ON DELETE CASCADE
);

CREATE TABLE "avatar_cleanup_tasks" (
  candidate_id TEXT PRIMARY KEY
);

CREATE TABLE "avatar_job" (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1) REFERENCES avatar_state(singleton) ON DELETE CASCADE,
  avatar_job_id TEXT NOT NULL,
  candidate_id TEXT NOT NULL REFERENCES avatar_candidates(candidate_id) ON DELETE CASCADE,
  status TEXT NOT NULL CHECK(status IN ('pending','running','partial','ready','failed')),
  next_attempt_at DATETIME,
  slots_json TEXT NOT NULL CHECK(json_valid(slots_json))
);

CREATE TABLE "avatar_motion_plans" (
  candidate_id TEXT PRIMARY KEY REFERENCES avatar_candidates(candidate_id) ON DELETE CASCADE,
  avatar_job_id TEXT NOT NULL,
  assets_json TEXT NOT NULL CHECK(json_valid(assets_json)),
  plan_json TEXT NOT NULL CHECK(json_valid(plan_json))
);

CREATE TABLE "avatar_working_state" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "image_path" TEXT,
  "dark_image_path" TEXT,
  CHECK ((image_path <> '')),
  CHECK ((dark_image_path <> '')),
  CHECK (((image_path IS NOT NULL) OR (dark_image_path IS NOT NULL))),
  FOREIGN KEY (singleton) REFERENCES avatar_state(singleton) ON DELETE CASCADE
);

CREATE TABLE "browser_grants" (
  "session_id" TEXT NOT NULL,
  "browser_run_id" TEXT NOT NULL,
  "origin" TEXT NOT NULL,
  "expires_at" DATETIME NOT NULL,
  PRIMARY KEY (session_id, browser_run_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  FOREIGN KEY (origin) REFERENCES permission_sites(origin)
);

CREATE TABLE "browser_runs" (
  "session_id" TEXT NOT NULL,
  "browser_run_id" TEXT NOT NULL,
  "work_id" TEXT,
  "status" TEXT NOT NULL,
  "controller" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "url" TEXT NOT NULL DEFAULT (''),
  "reason" TEXT NOT NULL DEFAULT (''),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "expires_at" DATETIME NOT NULL,
  "runtime_kind" TEXT NOT NULL DEFAULT ('cloud'),
  "installation_id" TEXT,
  "latest_screenshot_json" TEXT CHECK (latest_screenshot_json IS NULL OR (json_valid(latest_screenshot_json) AND json_type(latest_screenshot_json) = 'object')),
  "latest_tab_json" TEXT CHECK (latest_tab_json IS NULL OR (json_valid(latest_tab_json) AND json_type(latest_tab_json) IN ('object','null'))),
  CHECK ((status IN ('starting', 'ready', 'waiting_for_user', 'closed', 'failed', 'interrupted'))),
  CHECK ((controller IN ('assistant', 'user', 'none'))),
  CHECK ((revision > 0)),
  CHECK (((status IN ('closed', 'failed', 'interrupted')) = (controller = 'none'))),
  PRIMARY KEY (session_id, browser_run_id),
  FOREIGN KEY (session_id) REFERENCES session_settings(session_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  CHECK ((((status <> 'waiting_for_user') OR (controller = 'assistant')) AND ((status <> 'starting') OR (controller = 'assistant') OR ((controller = 'user') AND (work_id IS NULL))))),
  CHECK ((((runtime_kind = 'cloud') AND (installation_id IS NULL)) OR ((runtime_kind = 'device') AND (installation_id IS NOT NULL)))),
  FOREIGN KEY (installation_id) REFERENCES ios_installations(installation_id)
);

CREATE TABLE "browser_task_grants" (
  grant_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  work_id TEXT NOT NULL REFERENCES work_items(work_id) ON DELETE CASCADE,
  origin TEXT NOT NULL,
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  UNIQUE(session_id,work_id,origin)
);

CREATE TABLE "connector_permissions" (
  connector_id TEXT PRIMARY KEY,
  revision_sha256 TEXT NOT NULL,
  overrides_json TEXT NOT NULL CHECK(json_valid(overrides_json)),
  CHECK (revision_sha256 IS NULL OR (typeof(revision_sha256)='text' AND length(revision_sha256)=64 AND revision_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "connector_research_pointers" (
  "session_id" TEXT NOT NULL,
  "research_generation" INTEGER NOT NULL,
  "connector_id" TEXT NOT NULL,
  "account_id" TEXT NOT NULL,
  "generation" INTEGER NOT NULL,
  "plan_sha256" TEXT NOT NULL,
  "method_id" TEXT NOT NULL,
  "observation_id" TEXT NOT NULL,
  "source_id" TEXT NOT NULL,
  PRIMARY KEY (session_id, research_generation, connector_id, account_id, generation, plan_sha256, method_id, observation_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  FOREIGN KEY (source_id) REFERENCES connector_research_sources(source_id) ON DELETE CASCADE,
  CHECK (plan_sha256 IS NULL OR (typeof(plan_sha256)='text' AND length(plan_sha256)=64 AND plan_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "connector_research_sources" (
  "source_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "research_generation" INTEGER NOT NULL,
  "connector_id" TEXT NOT NULL,
  "account_id" TEXT NOT NULL,
  "generation" INTEGER NOT NULL,
  "plan_sha256" TEXT NOT NULL,
  "method_id" TEXT NOT NULL,
  "observation_id" TEXT NOT NULL,
  "source_json" TEXT NOT NULL CHECK ("source_json" IS NULL OR json_valid("source_json")),
  "protected_evidence_json" TEXT NOT NULL CHECK ("protected_evidence_json" IS NULL OR json_valid("protected_evidence_json")),
  "observed_at" DATETIME NOT NULL,
  "verified_at" DATETIME NOT NULL,
  "expires_at" DATETIME NOT NULL,
  CHECK ((research_generation > 0)),
  CHECK ((json_type(source_json) = 'object')),
  CHECK ((json_type(protected_evidence_json) = 'object')),
  CHECK ((expires_at > observed_at)),
  PRIMARY KEY (source_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  CHECK (plan_sha256 IS NULL OR (typeof(plan_sha256)='text' AND length(plan_sha256)=64 AND plan_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "connector_sync_accounts" (
  "connector_id" TEXT NOT NULL,
  "account_id" TEXT NOT NULL,
  "fetch_kind" TEXT NOT NULL,
  "generation" INTEGER NOT NULL,
  "plan_sha256" TEXT NOT NULL,
  "interval_seconds" INTEGER NOT NULL CHECK (interval_seconds % 60 = 0),
  "cursors_json" TEXT NOT NULL DEFAULT ('{}') CHECK ("cursors_json" IS NULL OR json_valid("cursors_json")),
  "next_due_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "scheduled_at" DATETIME,
  "lease_token" TEXT,
  "lease_expires_at" DATETIME,
  "last_outcome" TEXT NOT NULL DEFAULT ('never'),
  "settled_at" DATETIME,
  CHECK ((generation > 0)),
  CHECK ((length(plan_sha256) = 64)),
  CHECK (((interval_seconds >= 60) AND (interval_seconds <= 9223372020))),
  CHECK ((json_type(cursors_json) = 'object')),
  CHECK ((last_outcome IN ('never', 'complete', 'permission_denied', 'unavailable', 'page_limit', 'outcome_unknown'))),
  CHECK (((lease_token IS NULL) = (lease_expires_at IS NULL))),
  CHECK (((lease_token IS NULL) OR (scheduled_at IS NOT NULL))),
  PRIMARY KEY (connector_id, account_id),
  CHECK (plan_sha256 IS NULL OR (typeof(plan_sha256)='text' AND length(plan_sha256)=64 AND plan_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "connector_sync_observations" (
  "connector_id" TEXT NOT NULL,
  "account_id" TEXT NOT NULL,
  "generation" INTEGER NOT NULL,
  "method_id" TEXT NOT NULL,
  "observation_id" TEXT NOT NULL,
  "evidence_json" TEXT NOT NULL CHECK ("evidence_json" IS NULL OR json_valid("evidence_json")),
  "observed_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "expires_at" DATETIME NOT NULL,
  CHECK ((generation > 0)),
  CHECK ((json_type(evidence_json) = 'object')),
  PRIMARY KEY (connector_id, account_id, generation, method_id, observation_id),
  FOREIGN KEY (connector_id, account_id) REFERENCES connector_sync_accounts(connector_id, account_id)
);

CREATE TABLE "connector_waits" (
  work_id TEXT NOT NULL REFERENCES work_executions(work_id) ON DELETE CASCADE,
  connector_id TEXT NOT NULL,
  name TEXT NOT NULL,
  expires_at DATETIME NOT NULL,
  PRIMARY KEY(work_id,connector_id)
);

CREATE TABLE "app_actions" (
  app_id TEXT NOT NULL REFERENCES apps(app_id) ON DELETE CASCADE,
  action_id TEXT NOT NULL,
  action_sha256 TEXT NOT NULL,
  started_at DATETIME NOT NULL,
  PRIMARY KEY(app_id,action_id),
  CHECK (action_sha256 IS NULL OR (typeof(action_sha256)='text' AND length(action_sha256)=64 AND action_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_calls" (
  app_id TEXT NOT NULL,
  action_id TEXT NOT NULL,
  call_seq INTEGER NOT NULL CHECK(call_seq BETWEEN 0 AND 20),
  call_sha256 TEXT NOT NULL,
  effect_id TEXT NOT NULL UNIQUE,
  result_json TEXT CHECK(result_json IS NULL OR json_valid(result_json)),
  PRIMARY KEY(app_id,action_id,call_seq),
  FOREIGN KEY(app_id,action_id) REFERENCES app_actions(app_id,action_id) ON DELETE CASCADE,
  CHECK (call_sha256 IS NULL OR (typeof(call_sha256)='text' AND length(call_sha256)=64 AND call_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_images" (
  app_id TEXT NOT NULL REFERENCES apps(app_id) ON DELETE CASCADE,
  image_id TEXT NOT NULL,
  content BLOB NOT NULL CHECK(length(content) BETWEEN 1 AND 8388608),
  preview BLOB NOT NULL CHECK(length(preview) BETWEEN 1 AND 65536),
  PRIMARY KEY(app_id,image_id)
);

CREATE TABLE "app_public_search_rules" (
  "app_id" TEXT NOT NULL,
  "schedule_id" TEXT NOT NULL,
  "mode" TEXT NOT NULL,
  CHECK (((schedule_id = '') OR (schedule_id REGEXP '^[A-Za-z0-9_-]{1,128}$'))),
  CHECK ((mode IN ('allow', 'deny'))),
  PRIMARY KEY (app_id, schedule_id),
  FOREIGN KEY (app_id) REFERENCES apps(app_id) ON DELETE CASCADE
);

CREATE TABLE "apps" (
  "app_id" TEXT NOT NULL,
  "publication_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "state_json" TEXT NOT NULL CHECK ("state_json" IS NULL OR json_valid("state_json")),
  "origin_work_id" TEXT,
  "origin_session_id" TEXT,
  "origin_sha256" TEXT,
  CHECK ((publication_id REGEXP '^[0-9a-f]{64}$')),
  CHECK ((revision >= 1)),
  CHECK ((json_type(state_json) = 'object')),
  CHECK ((((origin_work_id IS NULL) AND (origin_session_id IS NULL) AND (origin_sha256 IS NULL)) OR ((origin_work_id IS NOT NULL) AND (origin_session_id IS NOT NULL) AND (octet_length(origin_sha256) = 64)))),
  PRIMARY KEY (app_id),
  FOREIGN KEY (app_id) REFERENCES sessions(session_id),
  CHECK (publication_id IS NULL OR (typeof(publication_id)='text' AND length(publication_id)=64 AND publication_id NOT GLOB '*[^0-9a-f]*')),
  CHECK (origin_sha256 IS NULL OR (typeof(origin_sha256)='text' AND length(origin_sha256)=64 AND origin_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_followups" (
  "job_id" TEXT NOT NULL,
  "app_id" TEXT NOT NULL,
  "publication_id" TEXT NOT NULL,
  "query_name" TEXT NOT NULL,
  "args_json" TEXT NOT NULL CHECK ("args_json" IS NULL OR json_valid("args_json")),
  "origin_work_id" TEXT NOT NULL,
  "origin_session_id" TEXT NOT NULL,
  "followup_sha256" TEXT NOT NULL,
  CHECK ((query_name REGEXP '^[a-z][a-z0-9_]{0,63}$')),
  CHECK ((json_type(args_json) = 'object')),
  CHECK ((octet_length(followup_sha256) = 64)),
  PRIMARY KEY (job_id),
  FOREIGN KEY (job_id) REFERENCES jobs(job_id) ON DELETE CASCADE,
  FOREIGN KEY (app_id, publication_id) REFERENCES app_publications(app_id, publication_id),
  CHECK (publication_id IS NULL OR (typeof(publication_id)='text' AND length(publication_id)=64 AND publication_id NOT GLOB '*[^0-9a-f]*')),
  CHECK (followup_sha256 IS NULL OR (typeof(followup_sha256)='text' AND length(followup_sha256)=64 AND followup_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_publications" (
  "app_id" TEXT NOT NULL,
  "publication_id" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "html" TEXT NOT NULL,
  "program" TEXT NOT NULL,
  "definition_json" TEXT NOT NULL CHECK ("definition_json" IS NULL OR json_valid("definition_json")),
  "published_at" DATETIME NOT NULL,
  action_scope TEXT NOT NULL CHECK (action_scope REGEXP '^[0-9a-f]{64}$'),
  PRIMARY KEY (app_id, publication_id),
  FOREIGN KEY (app_id) REFERENCES apps(app_id),
  CHECK ((publication_id REGEXP '^[0-9a-f]{64}$')),
  CHECK (publication_id IS NULL OR (typeof(publication_id)='text' AND length(publication_id)=64 AND publication_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_receipts" (
  "app_id" TEXT NOT NULL,
  "action_id" TEXT NOT NULL,
  "publication_id" TEXT NOT NULL,
  "action_sha256" TEXT NOT NULL,
  "reply_json" TEXT NOT NULL CHECK ("reply_json" IS NULL OR json_valid("reply_json")),
  CHECK ((octet_length(action_sha256) = 64)),
  PRIMARY KEY (app_id, action_id),
  FOREIGN KEY (app_id, publication_id) REFERENCES app_publications(app_id, publication_id),
  CHECK (publication_id IS NULL OR (typeof(publication_id)='text' AND length(publication_id)=64 AND publication_id NOT GLOB '*[^0-9a-f]*')),
  CHECK (action_sha256 IS NULL OR (typeof(action_sha256)='text' AND length(action_sha256)=64 AND action_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_schedule_runs" (
  "app_id" TEXT NOT NULL,
  "schedule_id" TEXT NOT NULL,
  "scheduled_at" DATETIME NOT NULL,
  "action_id" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "attempt_count" INTEGER NOT NULL,
  "lease_expires_at" DATETIME,
  "started_at" DATETIME NOT NULL,
  "finished_at" DATETIME,
  "revision" INTEGER,
  "error_code" TEXT NOT NULL DEFAULT (''),
  "is_public_search_revoked" INTEGER NOT NULL DEFAULT (false) CHECK (is_public_search_revoked IN (0,1)),
  CHECK ((status IN ('running', 'succeeded', 'failed'))),
  CHECK ((attempt_count > 0)),
  CHECK ((revision > 0)),
  CHECK (((status = 'running') = (lease_expires_at IS NOT NULL))),
  CHECK (((status <> 'running') = (finished_at IS NOT NULL))),
  CHECK (((status = 'succeeded') = (revision IS NOT NULL))),
  CHECK (((status = 'failed') = (error_code <> ''))),
  PRIMARY KEY (app_id, schedule_id, scheduled_at),
  UNIQUE (action_id),
  FOREIGN KEY (app_id, schedule_id) REFERENCES app_schedules(app_id, schedule_id)
);

CREATE TABLE "app_schedules" (
  "app_id" TEXT NOT NULL,
  "schedule_id" TEXT NOT NULL,
  "publication_id" TEXT NOT NULL,
  "action_name" TEXT NOT NULL,
  "args_json" TEXT NOT NULL CHECK ("args_json" IS NULL OR json_valid("args_json")),
  "run_at" DATETIME,
  "cron" TEXT NOT NULL,
  "time_zone" TEXT NOT NULL,
  "next_run_at" DATETIME,
  "status" TEXT NOT NULL,
  "max_runs" INTEGER,
  CHECK ((schedule_id REGEXP '^[A-Za-z0-9_-]{1,128}$')),
  CHECK ((action_name REGEXP '^[a-z][a-z0-9_]{0,63}$')),
  CHECK ((json_type(args_json) = 'object')),
  CHECK ((status IN ('active', 'paused', 'completed', 'deleted', 'stale'))),
  CHECK (((run_at IS NULL) <> (cron = ''))),
  CHECK (((status NOT IN ('completed', 'deleted', 'stale')) OR (next_run_at IS NULL))),
  PRIMARY KEY (app_id, schedule_id),
  FOREIGN KEY (app_id, publication_id) REFERENCES app_publications(app_id, publication_id),
  CHECK (((max_runs IS NULL) OR ((max_runs > 0) AND (run_at IS NULL)))),
  CHECK (publication_id IS NULL OR (typeof(publication_id)='text' AND length(publication_id)=64 AND publication_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "app_tasks" (
  "work_id" TEXT NOT NULL,
  "app_id" TEXT NOT NULL,
  "publication_id" TEXT NOT NULL,
  "origin_action_name" TEXT NOT NULL,
  "origin_action_id" TEXT NOT NULL,
  "expected_action_name" TEXT NOT NULL,
  "callback_action_id" TEXT NOT NULL,
  "expires_at" DATETIME NOT NULL,
  "is_retired" INTEGER NOT NULL DEFAULT (false) CHECK (is_retired IN (0,1)),
  "callback_revision" INTEGER,
  CHECK ((origin_action_name REGEXP '^[a-z][a-z0-9_]{0,63}$')),
  CHECK ((expected_action_name REGEXP '^[a-z][a-z0-9_]{0,63}$')),
  CHECK ((callback_action_id REGEXP '^app_task_callback_[0-9a-f]{32}$')),
  CHECK ((callback_revision > 0)),
  PRIMARY KEY (work_id),
  UNIQUE (callback_action_id),
  UNIQUE (app_id, origin_action_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (app_id, publication_id) REFERENCES app_publications(app_id, publication_id),
  FOREIGN KEY (app_id, origin_action_id) REFERENCES app_receipts(app_id, action_id) DEFERRABLE INITIALLY DEFERRED,
  CHECK (publication_id IS NULL OR (typeof(publication_id)='text' AND length(publication_id)=64 AND publication_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "work_executions" (
  "work_id" TEXT NOT NULL,
  "generation" INTEGER NOT NULL DEFAULT (0),
  "lease_expires_at" DATETIME,
  "checkpoint_json" TEXT CHECK ("checkpoint_json" IS NULL OR json_valid("checkpoint_json")),
  "failed_attempt_count" INTEGER NOT NULL DEFAULT (0),
  "input_message_id" TEXT,
  "activity_kind" TEXT,
  "installation_id" TEXT,
  "approval_id" TEXT,
  "approval_expires_at" DATETIME,
  "activity_title" TEXT,
  "activity_title_source_at" DATETIME,
  "activity_title_at" DATETIME,
  PRIMARY KEY (work_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  CHECK ((failed_attempt_count >= 0)),
  FOREIGN KEY (input_message_id) REFERENCES messages(message_id),
  FOREIGN KEY (installation_id) REFERENCES ios_installations(installation_id),
  FOREIGN KEY (approval_id) REFERENCES approvals(approval_id) ON DELETE SET NULL,
  CHECK ((activity_kind IN ('setting_goal', 'creating_file', 'editing_file', 'searching_memory', 'creating_image', 'searching_web', 'browsing_web', 'creating_video'))),
  CHECK ((((activity_title IS NULL) AND (activity_title_source_at IS NULL) AND (activity_title_at IS NULL)) OR ((activity_title IS NOT NULL) AND ((length(activity_title) >= 1) AND (length(activity_title) <= 24)) AND (activity_title_source_at IS NOT NULL) AND (activity_title_at IS NOT NULL))))
);

CREATE TABLE "feed_events" (
  "revision" INTEGER PRIMARY KEY AUTOINCREMENT,
  "kind" TEXT NOT NULL,
  "post_id" TEXT,
  "feed_work_id" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "previous_reaction" TEXT,
  "reaction" TEXT,
  "discussion_message_id" TEXT,
  "discussion_session_id" TEXT,
  CHECK ((previous_reaction IN ('like', 'love', 'dislike'))),
  CHECK ((reaction IN ('like', 'love', 'dislike'))),
  CHECK ((kind IN ('post_published', 'reaction_changed', 'discussion_recorded', 'preferences_changed', 'run_changed', 'schedule_changed', 'share_recorded', 'post_seen', 'post_changed', 'post_deleted', 'order_changed', 'discussion_withdrawn')))
);

CREATE TABLE "feed_images" (
  "image_id" TEXT NOT NULL,
  "media_type" TEXT NOT NULL,
  "content" BLOB NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((image_id REGEXP '^[a-f0-9]{64}$')),
  CHECK ((media_type IN ('image/png', 'image/jpeg'))),
  CHECK (((octet_length(content) >= 1) AND (octet_length(content) <= 524288))),
  PRIMARY KEY (image_id),
  CHECK (image_id IS NULL OR (typeof(image_id)='text' AND length(image_id)=64 AND image_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "feed_operations" (
  "operation_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "input_sha256" TEXT NOT NULL,
  "result_json" TEXT NOT NULL CHECK ("result_json" IS NULL OR json_valid("result_json")),
  PRIMARY KEY (operation_id),
  CHECK (input_sha256 IS NULL OR (typeof(input_sha256)='text' AND length(input_sha256)=64 AND input_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "feed_post_reads" (
  "post_id" TEXT NOT NULL,
  "seen_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (post_id)
);

CREATE TABLE "feed_posts" (
  "post_id" TEXT NOT NULL,
  "feed_work_id" TEXT,
  "origin" TEXT NOT NULL,
  "category" TEXT,
  "title" TEXT NOT NULL,
  "body" TEXT NOT NULL,
  "why" TEXT,
  "source_url" TEXT,
  "image_session_id" TEXT,
  "image_artifact_id" TEXT,
  "published_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "reaction" TEXT,
  "reaction_at" DATETIME,
  "discussion_count" INTEGER NOT NULL DEFAULT (0),
  "edition_work_id" TEXT,
  "position" INTEGER NOT NULL DEFAULT (0),
  "revision" INTEGER NOT NULL DEFAULT (0),
  "sort_at" DATETIME,
  "sort_post_id" TEXT,
  "editorial_json" TEXT NOT NULL DEFAULT ('{}') CHECK ("editorial_json" IS NULL OR json_valid("editorial_json")),
  icon TEXT NOT NULL DEFAULT 'newspaper' CHECK (icon <> ''),
  deleted_at DATETIME,
  CHECK ((origin IN ('intro', 'generated'))),
  CHECK ((reaction IN ('like', 'love', 'dislike'))),
  PRIMARY KEY (post_id),
  UNIQUE (feed_work_id),
  FOREIGN KEY (feed_work_id) REFERENCES feed_runs(work_id) ON DELETE SET NULL,
  UNIQUE (edition_work_id, "position"),
  FOREIGN KEY (edition_work_id) REFERENCES feed_runs(work_id) ON DELETE SET NULL,
  CHECK ((("position" >= 0) AND ("position" <= 6))),
  CHECK (((edition_work_id IS NULL) OR ((feed_work_id IS NULL) AND ("position" > 0)))),
  CHECK (((sort_at IS NULL) = (sort_post_id IS NULL))),
  CHECK ((json_type(editorial_json) = 'object'))
);

CREATE TABLE "feed_preferences" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "prompt" TEXT NOT NULL,
  "revision" INTEGER NOT NULL DEFAULT (0),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "pending_revision" INTEGER,
  "pending_locale" TEXT,
  CHECK (((pending_locale IS NULL) OR (pending_revision IS NOT NULL)))
);

CREATE TABLE "feed_prompt_query_plan" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "prompt_sha256" TEXT NOT NULL,
  "testimony_sha256" TEXT NOT NULL,
  "composer_version" INTEGER NOT NULL,
  "questions_json" TEXT NOT NULL CHECK ("questions_json" IS NULL OR json_valid("questions_json")),
  "composed_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((octet_length(prompt_sha256) = 64)),
  CHECK ((octet_length(testimony_sha256) = 64)),
  CHECK ((composer_version > 0)),
  CHECK (((json_type(questions_json) = 'array') AND ((json_array_length(questions_json) >= 3) AND (json_array_length(questions_json) <= 5)))),
  CHECK (prompt_sha256 IS NULL OR (typeof(prompt_sha256)='text' AND length(prompt_sha256)=64 AND prompt_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (testimony_sha256 IS NULL OR (typeof(testimony_sha256)='text' AND length(testimony_sha256)=64 AND testimony_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "feed_reading_positions" (
  "view_id" TEXT NOT NULL,
  "position" INTEGER NOT NULL,
  "post_id" TEXT NOT NULL,
  CHECK (("position" > 0)),
  PRIMARY KEY (view_id, "position"),
  UNIQUE (view_id, post_id),
  FOREIGN KEY (view_id) REFERENCES feed_reading_views(view_id) ON DELETE CASCADE,
  FOREIGN KEY (post_id) REFERENCES feed_posts(post_id) ON DELETE CASCADE
);

CREATE TABLE "feed_reading_views" (
  "view_id" TEXT NOT NULL,
  "time_zone" TEXT NOT NULL,
  "is_ranked" INTEGER NOT NULL CHECK (is_ranked IN (0,1)),
  "revision" INTEGER NOT NULL,
  "opened_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "expires_at" DATETIME NOT NULL,
  PRIMARY KEY (view_id)
);

CREATE TABLE "feed_records" (
  work_id TEXT NOT NULL REFERENCES work_executions(work_id) ON DELETE CASCADE,
  record_id TEXT NOT NULL,
  payload_json TEXT NOT NULL CHECK(json_valid(payload_json)),
  PRIMARY KEY(work_id,record_id)
);

CREATE TABLE "feed_runs" (
  "terminal_reason" TEXT NOT NULL DEFAULT '',
  "stage_metrics_json" TEXT CHECK (stage_metrics_json IS NULL OR json_valid(stage_metrics_json)),
  "work_id" TEXT NOT NULL,
  "prompt_snapshot" TEXT NOT NULL,
  "source_url" TEXT,
  "image_artifact_id" TEXT,
  "started_at" DATETIME,
  "slot_id" TEXT,
  "trigger_kind" TEXT NOT NULL,
  "prompt_revision" INTEGER NOT NULL,
  "locale" TEXT,
  "visit_date" DATE,
  "coverage_snapshot_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("coverage_snapshot_json" IS NULL OR json_valid("coverage_snapshot_json")),
  "feedback_snapshot_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("feedback_snapshot_json" IS NULL OR json_valid("feedback_snapshot_json")),
  "feedback_revision" INTEGER NOT NULL DEFAULT (0),
  "is_closed_empty" INTEGER NOT NULL DEFAULT (false) CHECK (is_closed_empty IN (0,1)),
  PRIMARY KEY (work_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  UNIQUE (slot_id),
  CHECK (((trigger_kind = 'scheduled') = (slot_id IS NOT NULL))),
  CHECK (((trigger_kind = 'visit') = (visit_date IS NOT NULL))),
  CHECK (((trigger_kind <> 'brief_changed') OR (prompt_revision IS NOT NULL))),
  CHECK ((trigger_kind IN ('manual', 'scheduled', 'brief_changed', 'visit', 'regenerate')))
);

CREATE TABLE "feed_schedule" (
  "is_edition_notification_enabled" INTEGER NOT NULL DEFAULT 1 CHECK (is_edition_notification_enabled IN (0,1)),
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "is_enabled" INTEGER NOT NULL DEFAULT (true) CHECK (is_enabled IN (0,1)),
  "local_time" TEXT NOT NULL DEFAULT ('09:00'),
  "time_zone" TEXT NOT NULL DEFAULT ('UTC'),
  "revision" INTEGER NOT NULL DEFAULT (0),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "policy" TEXT NOT NULL DEFAULT ('system'),
  CHECK ((local_time REGEXP '^([01][0-9]|2[0-3]):[0-5][0-9]$')),
  CHECK ((policy IN ('activity', 'system')))
);

CREATE TABLE "feed_schedule_slots" (
  "slot_id" TEXT NOT NULL,
  "lane" TEXT NOT NULL,
  "policy" TEXT NOT NULL,
  "schedule_revision" INTEGER NOT NULL,
  "opens_at" DATETIME NOT NULL,
  "closes_at" DATETIME NOT NULL,
  "status" TEXT NOT NULL,
  "reason" TEXT NOT NULL,
  "work_id" TEXT,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((lane IN ('edition', 'pulse', 'continuation'))),
  CHECK ((status IN ('waiting', 'admitted', 'skipped', 'expired'))),
  CHECK ((closes_at > opens_at)),
  PRIMARY KEY (slot_id),
  UNIQUE (work_id),
  FOREIGN KEY (work_id) REFERENCES feed_runs(work_id) ON DELETE SET NULL,
  CHECK ((policy IN ('activity', 'system')))
);

CREATE TABLE "feed_settings" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "controls_json" TEXT NOT NULL DEFAULT ('{}') CHECK ("controls_json" IS NULL OR json_valid("controls_json")),
  CHECK ((json_type(controls_json) = 'object'))
);

CREATE TABLE "feed_taste_projections" (
  "session_id" TEXT NOT NULL,
  "prompt_revision" INTEGER NOT NULL,
  "projection_version" INTEGER NOT NULL,
  "input_sha256" TEXT NOT NULL,
  "notes_json" TEXT NOT NULL CHECK ("notes_json" IS NULL OR json_valid("notes_json")),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((octet_length(input_sha256) = 64)),
  CHECK (((json_type(notes_json) = 'array') AND (json_array_length(notes_json) <= 12))),
  PRIMARY KEY (session_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  CHECK (input_sha256 IS NULL OR (typeof(input_sha256)='text' AND length(input_sha256)=64 AND input_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "feed_visits" (
  "visit_id" TEXT NOT NULL,
  "visited_at" DATETIME NOT NULL,
  "locale" TEXT NOT NULL,
  "result_json" TEXT NOT NULL CHECK ("result_json" IS NULL OR json_valid("result_json")),
  PRIMARY KEY (visit_id)
);

CREATE TABLE "feed_continuation_batches" (
  "batch_id" TEXT NOT NULL,
  "prompt_revision" INTEGER NOT NULL,
  "locale" TEXT NOT NULL,
  "plan_json" TEXT NOT NULL CHECK ("plan_json" IS NULL OR json_valid("plan_json")),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "lease_expires_at" DATETIME NOT NULL,
  "expires_at" DATETIME NOT NULL,
  "finished_at" DATETIME,
  "reason" TEXT,
  "protocol_version" INTEGER NOT NULL DEFAULT (2),
  "work_id" TEXT,
  "started_at" DATETIME,
  "run_expires_at" DATETIME,
  CHECK ((reason IN ('complete', 'quiet', 'interrupted', 'failed', 'source_unavailable'))),
  CHECK (((finished_at IS NULL) = (reason IS NULL))),
  PRIMARY KEY (batch_id),
  UNIQUE (work_id),
  CHECK ((protocol_version = 2)),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  CHECK (((started_at IS NULL) = (run_expires_at IS NULL))),
  CHECK (((work_id IS NOT NULL) OR (started_at IS NULL))),
  CHECK (((work_id IS NULL) OR (protocol_version = 2)))
);

CREATE TABLE "feed_continuation_receipts" (
  "post_id" TEXT NOT NULL,
  "batch_id" TEXT NOT NULL,
  "position" INTEGER NOT NULL,
  "title" TEXT NOT NULL,
  "body" TEXT NOT NULL,
  "why" TEXT NOT NULL,
  "category" TEXT,
  "source_url" TEXT,
  "published_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "story_sha256" TEXT,
  "normalized_source_url" TEXT,
  "body_sha256" TEXT,
  "editorial_json" TEXT NOT NULL DEFAULT ('{}') CHECK ("editorial_json" IS NULL OR json_valid("editorial_json")),
  icon TEXT NOT NULL DEFAULT 'newspaper' CHECK (icon <> ''),
  deleted_at DATETIME,
  CHECK ((("position" >= 0) AND ("position" <= 3))),
  PRIMARY KEY (post_id),
  UNIQUE (batch_id, "position"),
  FOREIGN KEY (batch_id) REFERENCES feed_continuation_batches(batch_id) ON DELETE CASCADE,
  CHECK (((normalized_source_url IS NULL) = (body_sha256 IS NULL))),
  CHECK ((json_type(editorial_json) = 'object')),
  CHECK (story_sha256 IS NULL OR (typeof(story_sha256)='text' AND length(story_sha256)=64 AND story_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (body_sha256 IS NULL OR (typeof(body_sha256)='text' AND length(body_sha256)=64 AND body_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "goal_review_cursors" (
  session_id TEXT PRIMARY KEY REFERENCES sessions(session_id) ON DELETE CASCADE,
  through_event_seq INTEGER NOT NULL DEFAULT 0,
  checked_at DATETIME NOT NULL,
  backoff_seconds INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE "goal_entries" (
  "session_id" TEXT NOT NULL,
  "goal_id" TEXT NOT NULL,
  "entry_id" TEXT NOT NULL,
  "body" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "kind" TEXT NOT NULL DEFAULT ('progress'),
  "title" TEXT NOT NULL DEFAULT (''),
  PRIMARY KEY (session_id, goal_id, entry_id),
  FOREIGN KEY (session_id, goal_id) REFERENCES goals(session_id, goal_id),
  CHECK ((kind IN ('created', 'progress')))
);

CREATE TABLE "goal_evidence_records" (
  "session_id" TEXT NOT NULL,
  "goal_id" TEXT NOT NULL,
  "evidence_sha256" TEXT NOT NULL,
  "source_revision" INTEGER NOT NULL,
  "evidence_json" TEXT NOT NULL CHECK ("evidence_json" IS NULL OR json_valid("evidence_json")),
  "work_id" TEXT NOT NULL,
  PRIMARY KEY (session_id, goal_id, evidence_sha256),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  FOREIGN KEY (session_id, goal_id) REFERENCES goals(session_id, goal_id) ON DELETE CASCADE,
  CHECK (evidence_sha256 IS NULL OR (typeof(evidence_sha256)='text' AND length(evidence_sha256)=64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "goal_transitions" (
  "session_id" TEXT NOT NULL,
  "goal_id" TEXT NOT NULL,
  "target_revision" INTEGER NOT NULL,
  "before_goal_sha256" TEXT NOT NULL,
  "after_goal_sha256" TEXT NOT NULL,
  "before_goal_json" TEXT NOT NULL CHECK ("before_goal_json" IS NULL OR json_valid("before_goal_json")),
  "after_goal_json" TEXT NOT NULL CHECK ("after_goal_json" IS NULL OR json_valid("after_goal_json")),
  "origin" TEXT NOT NULL,
  "work_id" TEXT,
  "recorded_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((origin IN ('user_update', 'goal_bookkeeping'))),
  PRIMARY KEY (session_id, goal_id, target_revision),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (session_id, goal_id) REFERENCES goals(session_id, goal_id) ON DELETE CASCADE,
  CHECK (before_goal_sha256 IS NULL OR (typeof(before_goal_sha256)='text' AND length(before_goal_sha256)=64 AND before_goal_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (after_goal_sha256 IS NULL OR (typeof(after_goal_sha256)='text' AND length(after_goal_sha256)=64 AND after_goal_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "goals" (
  "session_id" TEXT NOT NULL,
  "goal_id" TEXT NOT NULL,
  "body" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "revision" INTEGER NOT NULL DEFAULT (1),
  "created_at" DATETIME DEFAULT (utc_now()),
  "updated_at" DATETIME DEFAULT (utc_now()),
  "title" TEXT NOT NULL DEFAULT (''),
  "summary" TEXT NOT NULL DEFAULT (''),
  "category" TEXT NOT NULL DEFAULT (''),
  "source" TEXT NOT NULL DEFAULT ('user_goal'),
  "tracking_key" TEXT,
  "parent_goal_id" TEXT,
  attention_kind TEXT NOT NULL DEFAULT 'does_not_need_attention' CHECK (attention_kind IN ('user_action_required','new_information','does_not_need_attention')),
  next_due_at DATETIME,
  follow_up_at DATETIME,
  reviewed_at DATETIME,
  deleted_at DATETIME,
  CHECK ((status IN ('active', 'paused', 'completed', 'archived'))),
  CHECK ((revision > 0)),
  PRIMARY KEY (session_id, goal_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  CHECK ((source IN ('user_goal', 'assistant_tracking'))),
  CHECK (((tracking_key IS NULL) OR (source = 'assistant_tracking'))),
  CHECK ((parent_goal_id <> goal_id)),
  FOREIGN KEY (session_id, parent_goal_id) REFERENCES goals(session_id, goal_id)
);

CREATE TABLE "idea_completion_receipts" (
  "execution_id" TEXT NOT NULL,
  "receipt_json" TEXT NOT NULL CHECK ("receipt_json" IS NULL OR json_valid("receipt_json")),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((json_type(receipt_json) = 'object')),
  PRIMARY KEY (execution_id),
  FOREIGN KEY (execution_id) REFERENCES idea_executions(execution_id) ON DELETE CASCADE
);

CREATE TABLE "idea_executions" (
  execution_id TEXT NOT NULL PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  idea_id TEXT NOT NULL,
  session_id TEXT NOT NULL REFERENCES sessions(session_id),
  mode TEXT NOT NULL CHECK(mode IN ('full','selectedItems')),
  item_ids_json TEXT NOT NULL CHECK(json_valid(item_ids_json) AND json_type(item_ids_json)='array'),
  app_id TEXT UNIQUE REFERENCES sessions(session_id),
  app_title TEXT NOT NULL,
  user_message_id TEXT NOT NULL UNIQUE REFERENCES messages(message_id),
  assistant_message_id TEXT NOT NULL UNIQUE REFERENCES messages(message_id),
  created_at DATETIME NOT NULL,
  CHECK((mode='full')=(json_array_length(item_ids_json)=0))
);

CREATE TABLE "idea_preferences" (
  "idea_id" TEXT NOT NULL PRIMARY KEY,
  "owner_session_id" TEXT REFERENCES sessions(session_id) ON DELETE CASCADE,
  "decision" TEXT NOT NULL DEFAULT '' CHECK (decision IN ('','dismissed')),
  "feedback" TEXT NOT NULL DEFAULT '' CHECK (feedback IN ('','feedback_up','feedback_down')),
  "reason" TEXT NOT NULL DEFAULT '',
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "idea_reconciliations" (
  "reconciliation_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "idea_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "previous_revision" INTEGER NOT NULL,
  "contract_sha256" TEXT NOT NULL,
  "original_local_sha256" TEXT NOT NULL,
  "effective_local_json" TEXT NOT NULL CHECK ("effective_local_json" IS NULL OR json_valid("effective_local_json")),
  "decision_json" TEXT NOT NULL CHECK ("decision_json" IS NULL OR json_valid("decision_json")),
  "review_json" TEXT NOT NULL CHECK ("review_json" IS NULL OR json_valid("review_json")),
  "recorded_at" DATETIME NOT NULL DEFAULT (utc_now()),
  UNIQUE (idea_id, work_id),
  FOREIGN KEY (idea_id) REFERENCES ideas(idea_id) ON DELETE CASCADE,
  FOREIGN KEY (work_id) REFERENCES work_items(work_id),
  CHECK (contract_sha256 IS NULL OR (typeof(contract_sha256)='text' AND length(contract_sha256)=64 AND contract_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (original_local_sha256 IS NULL OR (typeof(original_local_sha256)='text' AND length(original_local_sha256)=64 AND original_local_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "idea_schedules" (
  session_id TEXT PRIMARY KEY REFERENCES sessions(session_id) ON DELETE CASCADE,
  last_success_date TEXT NOT NULL DEFAULT '',
  is_pending INTEGER NOT NULL DEFAULT 0 CHECK (is_pending IN (0,1)),
  admitted_date TEXT NOT NULL DEFAULT '',
  work_id TEXT REFERENCES work_items(work_id) ON DELETE SET NULL,
  research_work_id TEXT REFERENCES work_items(work_id) ON DELETE SET NULL,
  mode TEXT NOT NULL CHECK(mode IN ('proactivity','paired','ideas'))
);

CREATE TABLE "image_imports" (
  "session_id" TEXT NOT NULL,
  "request_id" TEXT NOT NULL,
  "request_sha256" TEXT NOT NULL,
  "artifact_id" TEXT NOT NULL,
  "message_id" TEXT,
  CHECK ((octet_length(request_sha256) = 64)),
  PRIMARY KEY (session_id, request_id),
  FOREIGN KEY (message_id) REFERENCES messages(message_id),
  FOREIGN KEY (session_id, artifact_id) REFERENCES artifacts(session_id, artifact_id) ON DELETE CASCADE,
  CHECK (request_sha256 IS NULL OR (typeof(request_sha256)='text' AND length(request_sha256)=64 AND request_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "work_input_stickers" (
  request_id TEXT PRIMARY KEY NOT NULL REFERENCES work_inputs(request_id) ON DELETE CASCADE,
  sticker_id TEXT NOT NULL REFERENCES stickers(sticker_id),
  original_text TEXT NOT NULL
);

CREATE TABLE "ios_capabilities" (
  installation_id TEXT NOT NULL REFERENCES ios_installations(installation_id) ON DELETE CASCADE,
  capability_id TEXT NOT NULL CHECK(capability_id IN ('calendar','reminders','maps')),
  authorization TEXT NOT NULL CHECK(authorization IN ('authorized','notDetermined','denied','restricted')),
  is_enabled INTEGER NOT NULL CHECK (is_enabled IN (0,1)),
  updated_at DATETIME NOT NULL DEFAULT (utc_now()),
  generated_at DATETIME,
  synced_at DATETIME,
  snapshot_json TEXT CHECK(snapshot_json IS NULL OR (is_enabled AND authorization='authorized' AND capability_id<>'maps' AND json_valid(snapshot_json))),
  PRIMARY KEY(installation_id,capability_id)
);

CREATE TABLE "ios_installations" (
  "installation_id" TEXT NOT NULL,
  "token_sha256" TEXT NOT NULL,
  "alarmkit_authorization" TEXT NOT NULL,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((octet_length(token_sha256) = 64)),
  CHECK ((alarmkit_authorization IN ('unsupported', 'unknown', 'notDetermined', 'authorized', 'denied'))),
  PRIMARY KEY (installation_id),
  CHECK (token_sha256 IS NULL OR (typeof(token_sha256)='text' AND length(token_sha256)=64 AND token_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "ios_notification_settings" (
  "installation_id" TEXT NOT NULL,
  "is_enabled" INTEGER NOT NULL DEFAULT (false) CHECK (is_enabled IN (0,1)),
  "os_authorization" TEXT NOT NULL DEFAULT ('unknown'),
  "device_token" BLOB,
  "token_revision" INTEGER NOT NULL DEFAULT (0),
  "token_updated_at" DATETIME,
  "foreground_expires_at" DATETIME,
  CHECK ((os_authorization IN ('unknown', 'notDetermined', 'denied', 'authorized', 'provisional', 'ephemeral'))),
  CHECK (((octet_length(device_token) >= 1) AND (octet_length(device_token) <= 512))),
  PRIMARY KEY (installation_id),
  FOREIGN KEY (installation_id) REFERENCES ios_installations(installation_id)
);

CREATE TABLE "ios_notifications" (
  "notification_id" TEXT NOT NULL DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  "installation_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER,
  "target_kind" TEXT NOT NULL DEFAULT 'session' CHECK(target_kind IN ('session','feed')),
  "dedupe_key" TEXT,
  "feed_work_id" TEXT REFERENCES feed_runs(work_id) ON DELETE CASCADE,
  "new_count" INTEGER NOT NULL DEFAULT 0,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "expires_at" DATETIME NOT NULL,
  "next_attempt_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "attempt_count" INTEGER NOT NULL DEFAULT (0),
  "lease_expires_at" DATETIME,
  "submitted_at" DATETIME,
  CHECK ((status IN ('pending', 'sending', 'submitted', 'suppressed', 'expired', 'failed'))),
  CHECK ((attempt_count >= 0)),
  CHECK (((status = 'sending') = (lease_expires_at IS NOT NULL))),
  PRIMARY KEY (notification_id),
  UNIQUE (installation_id, event_seq),
  UNIQUE (installation_id, dedupe_key),
  CHECK ((target_kind='session' AND event_seq IS NOT NULL AND feed_work_id IS NULL) OR (target_kind='feed' AND event_seq IS NULL AND feed_work_id IS NOT NULL AND dedupe_key IS NOT NULL AND new_count>0)),
  FOREIGN KEY (installation_id) REFERENCES ios_notification_settings(installation_id),
  FOREIGN KEY (event_seq) REFERENCES messages(event_seq) ON DELETE CASCADE,
  FOREIGN KEY (session_id, event_seq) REFERENCES session_events(session_id, event_seq) ON DELETE CASCADE
);

CREATE TABLE "ios_voip_tokens" (
  installation_id TEXT PRIMARY KEY REFERENCES ios_installations(installation_id) ON DELETE CASCADE,
  device_token BLOB NOT NULL UNIQUE CHECK(length(device_token) BETWEEN 1 AND 512),
  updated_at DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "mailbox_message_links" (
  internet_message_id TEXT PRIMARY KEY,
  thread_id TEXT NOT NULL REFERENCES mailbox_threads(thread_id) ON DELETE CASCADE
);

CREATE TABLE "mailbox_messages" (
  message_seq INTEGER PRIMARY KEY AUTOINCREMENT,
  mail_message_id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL REFERENCES mailbox_threads(thread_id) ON DELETE CASCADE,
  uid_validity INTEGER NOT NULL,
  uid INTEGER NOT NULL,
  internet_message_id TEXT UNIQUE,
  references_json TEXT NOT NULL CHECK(json_valid(references_json)),
  sender TEXT NOT NULL,
  subject TEXT NOT NULL,
  received_at DATETIME NOT NULL,
  snippet TEXT NOT NULL,
  body TEXT NOT NULL,
  attachments_json TEXT NOT NULL CHECK(json_valid(attachments_json)),
  instruction TEXT NOT NULL,
  source TEXT NOT NULL CHECK(source IN ('owner','external')),
  status TEXT NOT NULL CHECK(status IN ('received','working','waiting_approval','done','failed','skipped')),
  reason TEXT NOT NULL,
  result TEXT NOT NULL DEFAULT '',
  is_retryable INTEGER NOT NULL DEFAULT 0 CHECK (is_retryable IN (0,1)),
  work_id TEXT UNIQUE,
  reply_status TEXT NOT NULL DEFAULT '',
  approval_id TEXT UNIQUE,
  draft_json TEXT CHECK(json_valid(draft_json)),
  expires_at DATETIME,
  UNIQUE(uid_validity,uid)
);

CREATE TABLE "mailbox_runs" (
  work_id TEXT PRIMARY KEY REFERENCES work_items(work_id) ON DELETE CASCADE,
  mail_message_id TEXT NOT NULL REFERENCES mailbox_messages(mail_message_id) ON DELETE CASCADE,
  started_at DATETIME NOT NULL
);

CREATE TABLE "mailbox_threads" (
  thread_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL UNIQUE REFERENCES sessions(session_id) ON DELETE CASCADE
);

CREATE TABLE "message_artifacts" (
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "artifact_id" TEXT NOT NULL,
  "position" INTEGER NOT NULL,
  PRIMARY KEY (session_id, event_seq, artifact_id),
  FOREIGN KEY (event_seq) REFERENCES messages(event_seq),
  FOREIGN KEY (session_id, event_seq) REFERENCES session_events(session_id, event_seq),
  FOREIGN KEY (session_id, artifact_id) REFERENCES artifacts(session_id, artifact_id)
);

CREATE TABLE "message_reactions" (
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "actor" TEXT NOT NULL,
  "emoji" TEXT NOT NULL,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((actor IN ('user', 'assistant'))),
  CHECK (((length(emoji) >= 1) AND (length(emoji) <= 16))),
  PRIMARY KEY (session_id, event_seq, actor),
  FOREIGN KEY (event_seq) REFERENCES messages(event_seq),
  FOREIGN KEY (session_id, event_seq) REFERENCES session_events(session_id, event_seq)
);

CREATE TABLE "message_parts" (
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL PRIMARY KEY DESC,
  "cards_json" TEXT NOT NULL CHECK(json_valid(cards_json) AND json_type(cards_json)='array' AND json_array_length(cards_json)<=4),
  "reply_to_json" TEXT CHECK(reply_to_json IS NULL OR (json_valid(reply_to_json) AND json_type(reply_to_json)='object')),
  CHECK (reply_to_json IS NOT NULL OR json_array_length(cards_json)>0),
  FOREIGN KEY (event_seq) REFERENCES messages(event_seq),
  FOREIGN KEY (session_id, event_seq) REFERENCES session_events(session_id, event_seq)
);

CREATE TABLE "model_pauses" (
  account_id TEXT PRIMARY KEY,
  config_modified_at DATETIME NOT NULL,
  next_attempt_at DATETIME NOT NULL,
  delay_seconds INTEGER NOT NULL CHECK (delay_seconds BETWEEN 1 AND 3600)
);

CREATE TABLE "model_usage_hours" (
  provider_id TEXT NOT NULL,
  hour_start_at DATETIME NOT NULL CHECK (substr(hour_start_at,15)='00:00.000000000+00:00'),
  model_id TEXT NOT NULL,
  category TEXT NOT NULL,
  call_count INTEGER NOT NULL,
  failure_count INTEGER NOT NULL,
  input_token_count INTEGER NOT NULL,
  cached_input_token_count INTEGER NOT NULL,
  output_token_count INTEGER NOT NULL,
  reasoning_token_count INTEGER NOT NULL,
  PRIMARY KEY (provider_id, hour_start_at, model_id, category)
) WITHOUT ROWID;

CREATE TABLE "onboarding_state" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "session_id" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "variant" TEXT NOT NULL,
  "locale" TEXT NOT NULL,
  "time_zone" TEXT NOT NULL,
  "revision" INTEGER NOT NULL DEFAULT (1),
  "work_id" TEXT,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((status IN ('setup', 'welcome_pending', 'awaiting_name', 'completed', 'existing'))),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id)
);

CREATE TABLE "onboarding_handoffs" (
  "lesson_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "prepare_work_id" TEXT NOT NULL,
  "delivery_work_id" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (lesson_id),
  UNIQUE (prepare_work_id),
  UNIQUE (delivery_work_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  FOREIGN KEY (prepare_work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (delivery_work_id) REFERENCES work_items(work_id)
);

CREATE TABLE "permission_policy" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "connectors" TEXT NOT NULL DEFAULT ('ask_sensitive'),
  "websites" TEXT NOT NULL DEFAULT ('ask_unfamiliar_or_sharing'),
  exec_mode TEXT NOT NULL DEFAULT 'ask' CHECK(exec_mode IN ('ask','deny')),
  level TEXT NOT NULL DEFAULT 'auto' CHECK(level IN ('ask','auto','full')),
  CHECK ((websites IN ('ask_unfamiliar_or_sharing', 'ask_always'))),
  CHECK ((revision > 0)),
  CHECK ((connectors IN ('ask_sensitive', 'ask_always')))
);

CREATE TABLE "permission_sites" (
  "origin" TEXT NOT NULL,
  "site_id" TEXT NOT NULL,
  "mode" TEXT,
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((mode IN ('ask', 'allow', 'deny'))),
  PRIMARY KEY (origin),
  UNIQUE (site_id)
);

CREATE TABLE "permission_website_catalog" (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  is_enabled INTEGER NOT NULL CHECK (is_enabled IN (0,1)),
  catalog_json TEXT NOT NULL CHECK(json_valid(catalog_json))
);

CREATE TABLE "permission_website_defaults" (
  rule_id TEXT PRIMARY KEY,
  origin TEXT NOT NULL UNIQUE,
  is_subdomain_included INTEGER NOT NULL CHECK (is_subdomain_included IN (0,1)),
  version TEXT NOT NULL
);

CREATE TABLE "permission_website_overrides" (
  rule_id TEXT PRIMARY KEY,
  is_disabled INTEGER NOT NULL CHECK (is_disabled IN (0,1))
);

CREATE TABLE "ideas" (
  "idea_id" TEXT NOT NULL,
  "owner_session_id" TEXT NOT NULL,
  "idea_key" TEXT NOT NULL,
  "summary_json" TEXT NOT NULL CHECK ("summary_json" IS NULL OR json_valid("summary_json")),
  "detail_json" TEXT NOT NULL CHECK ("detail_json" IS NULL OR json_valid("detail_json")),
  "sections_json" TEXT NOT NULL CHECK ("sections_json" IS NULL OR json_valid("sections_json")),
  "source_refs_json" TEXT NOT NULL CHECK ("source_refs_json" IS NULL OR json_valid("source_refs_json")) CHECK ("source_refs_json" IS NULL OR json_type("source_refs_json")='array'),
  "created_at" DATETIME NOT NULL,
  "is_active" INTEGER NOT NULL DEFAULT (true) CHECK (is_active IN (0,1)),
  "retired_at" DATETIME,
  "build_spec_json" TEXT CHECK ("build_spec_json" IS NULL OR json_valid("build_spec_json")),
  "source_context_json" TEXT CHECK ("source_context_json" IS NULL OR json_valid("source_context_json")),
  "public_sources_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("public_sources_json" IS NULL OR json_valid("public_sources_json")),
  "connector_sources_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("connector_sources_json" IS NULL OR json_valid("connector_sources_json")),
  "capability_research_json" TEXT CHECK ("capability_research_json" IS NULL OR json_valid("capability_research_json")),
  "authoring_review_json" TEXT CHECK ("authoring_review_json" IS NULL OR json_valid("authoring_review_json")),
  "local_research_json" TEXT CHECK ("local_research_json" IS NULL OR json_valid("local_research_json")),
  CHECK ((json_type(summary_json) = 'object')),
  CHECK ((json_type(detail_json) = 'object')),
  CHECK ((json_type(sections_json) = 'object')),
  CHECK ((is_active = (retired_at IS NULL))),
  PRIMARY KEY (idea_id),
  UNIQUE (owner_session_id, idea_key),
  FOREIGN KEY (owner_session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  CHECK (((build_spec_json IS NULL) OR (json_type(build_spec_json) = 'object'))),
  CHECK (((source_context_json IS NULL) OR (((json_type(source_context_json) = 'object') AND (json_type((source_context_json -> 'version')) = 'text') AND (json_type((source_context_json -> 'quote')) = 'text') AND ((source_context_json ->> 'version') REGEXP '^[a-f0-9]{64}$') AND ((octet_length((source_context_json ->> 'quote')) >= 1) AND (octet_length((source_context_json ->> 'quote')) <= 2048))) IS TRUE))),
  CHECK (((json_type(public_sources_json) = 'array') AND (json_array_length(public_sources_json) <= 9))),
  CHECK (((json_type(connector_sources_json) = 'array') AND (json_array_length(connector_sources_json) <= 4))),
  CHECK (((json_array_length(source_refs_json) <= 12) AND ((json_array_length(source_refs_json) > 0) OR (source_context_json IS NOT NULL) OR (json_array_length(connector_sources_json) > 0)))),
  CHECK (((capability_research_json IS NULL) OR (json_type(capability_research_json) = 'object'))),
  CHECK (((authoring_review_json IS NULL) OR (json_type(authoring_review_json) = 'object'))),
  CHECK (((local_research_json IS NULL) OR (json_type(local_research_json) = 'object')))
);

CREATE TABLE "preapprovals" (
  approval_id TEXT PRIMARY KEY NOT NULL REFERENCES approvals(approval_id) ON DELETE CASCADE,
  work_id TEXT NOT NULL REFERENCES work_items(work_id) ON DELETE CASCADE,
  target TEXT NOT NULL,
  target_sha256 TEXT NOT NULL CHECK(length(target_sha256)=64),
  policy_revision INTEGER NOT NULL,
  input_seq INTEGER NOT NULL,
  expires_at DATETIME NOT NULL,
  consumed_action_key TEXT,
  revoked_at DATETIME,
  UNIQUE(work_id,consumed_action_key),
  CHECK (target_sha256 IS NULL OR (typeof(target_sha256)='text' AND length(target_sha256)=64 AND target_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "proactivity_checks" (
  "session_id" TEXT NOT NULL,
  "context_sha256" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "checked_at" DATETIME NOT NULL,
  "packet_json" TEXT NOT NULL CHECK ("packet_json" IS NULL OR json_valid("packet_json")),
  "decision_json" TEXT CHECK ("decision_json" IS NULL OR json_valid("decision_json")),
  "reason" TEXT NOT NULL DEFAULT (''),
  PRIMARY KEY (session_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  CHECK (context_sha256 IS NULL OR (typeof(context_sha256)='text' AND length(context_sha256)=64 AND context_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "proactivity_delivery_turns" (
  "delivery_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "lease_token" TEXT NOT NULL,
  "lease_expires_at" DATETIME NOT NULL,
  "packet_json" TEXT NOT NULL CHECK ("packet_json" IS NULL OR json_valid("packet_json")),
  "decision_json" TEXT CHECK ("decision_json" IS NULL OR json_valid("decision_json")),
  "status" TEXT NOT NULL,
  "attempt_count" INTEGER NOT NULL DEFAULT (1),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  CHECK ((json_type(packet_json) = 'object')),
  CHECK ((status IN ('pending', 'reviewed', 'suppressed', 'delivered', 'stale', 'failed'))),
  CHECK (((attempt_count >= 1) AND (attempt_count <= 3))),
  PRIMARY KEY (delivery_id),
  FOREIGN KEY (delivery_id) REFERENCES deliveries(delivery_id) ON DELETE CASCADE,
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE
);

CREATE TABLE "proactivity_opportunities" (
  "session_id" TEXT NOT NULL,
  "opportunity_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "evidence_json" TEXT NOT NULL CHECK ("evidence_json" IS NULL OR json_valid("evidence_json")),
  "context_sha256" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "draft" TEXT NOT NULL,
  "reason" TEXT NOT NULL,
  "expires_at" DATETIME NOT NULL,
  "delivery_id" TEXT,
  "actual_delivered_text" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "delivered_at" DATETIME,
  "public_sources_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("public_sources_json" IS NULL OR json_valid("public_sources_json")),
  "connector_sources_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("connector_sources_json" IS NULL OR json_valid("connector_sources_json")),
  "capability_research_json" TEXT CHECK ("capability_research_json" IS NULL OR json_valid("capability_research_json")),
  "local_research_json" TEXT CHECK ("local_research_json" IS NULL OR json_valid("local_research_json")),
  CHECK ((status IN ('suppressed', 'pending', 'delivered', 'expired', 'stale'))),
  PRIMARY KEY (session_id, opportunity_id),
  UNIQUE (delivery_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  CHECK (((json_type(public_sources_json) = 'array') AND (json_array_length(public_sources_json) <= 9))),
  CHECK (((json_type(connector_sources_json) = 'array') AND (json_array_length(connector_sources_json) <= 4))),
  CHECK (((capability_research_json IS NULL) OR (json_type(capability_research_json) = 'object'))),
  CHECK (((local_research_json IS NULL) OR (json_type(local_research_json) = 'object'))),
  CHECK (context_sha256 IS NULL OR (typeof(context_sha256)='text' AND length(context_sha256)=64 AND context_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "process_controls" (
  "action_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "process_id" TEXT NOT NULL,
  "call_sha256" TEXT NOT NULL,
  "reply_json" TEXT,
  "reply_sha256" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "completed_at" DATETIME,
  CHECK ((octet_length(call_sha256) = 64)),
  CHECK (((reply_json IS NULL) OR (json_type((reply_json)) IN ('object', 'array')))),
  CHECK (((reply_sha256 IS NULL) OR (octet_length(reply_sha256) = 64))),
  CHECK (((reply_json IS NULL) = (reply_sha256 IS NULL))),
  CHECK (((reply_json IS NULL) = (completed_at IS NULL))),
  PRIMARY KEY (action_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  CHECK (process_id='' OR (typeof(process_id)='text' AND length(process_id)=64 AND process_id NOT GLOB '*[^0-9a-f]*')),
  CHECK (call_sha256 IS NULL OR (typeof(call_sha256)='text' AND length(call_sha256)=64 AND call_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (reply_json IS NULL OR json_valid(reply_json)),
  CHECK (reply_sha256 IS NULL OR (typeof(reply_sha256)='text' AND length(reply_sha256)=64 AND reply_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "process_receipts" (
  "action_id" TEXT NOT NULL,
  "work_id" TEXT,
  "session_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "call_id" TEXT NOT NULL,
  "step_seq" INTEGER NOT NULL,
  "process_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "completion_json" TEXT CHECK ("completion_json" IS NULL OR json_valid("completion_json")),
  "completion_sha256" TEXT,
  "receipt_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "received_seq" INTEGER,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "settled_at" DATETIME,
  "stop_reason" TEXT,
  "stop_requested_at" DATETIME,
  "stop_confirmed_at" DATETIME,
  "call_sha256" TEXT,
  "tool_reply_json" TEXT,
  "model_reply_json" TEXT,
  "model_reply_version" INTEGER,
  CHECK ((step_seq >= 0)),
  CHECK ((status IN ('pending', 'delivered', 'inline', 'discarded'))),
  UNIQUE (action_id),
  UNIQUE (process_id),
  UNIQUE (received_seq),
  UNIQUE (work_id, call_id, step_seq),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE SET NULL,
  CHECK (((call_sha256 IS NULL) OR (octet_length(call_sha256) = 64))),
  CHECK (((tool_reply_json IS NULL) OR (json_type((tool_reply_json)) = 'object'))),
  CHECK (((model_reply_json IS NULL) OR (json_type((model_reply_json)) = 'object'))),
  CHECK ((((model_reply_json IS NULL) AND (model_reply_version IS NULL)) OR ((model_reply_json IS NOT NULL) AND (model_reply_version IS NOT NULL) AND (model_reply_version = 1)))),
  CHECK (process_id IS NULL OR (typeof(process_id)='text' AND length(process_id)=64 AND process_id NOT GLOB '*[^0-9a-f]*')),
  CHECK (completion_sha256 IS NULL OR (typeof(completion_sha256)='text' AND length(completion_sha256)=64 AND completion_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (call_sha256 IS NULL OR (typeof(call_sha256)='text' AND length(call_sha256)=64 AND call_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (tool_reply_json IS NULL OR json_valid(tool_reply_json)),
  CHECK (model_reply_json IS NULL OR json_valid(model_reply_json))
);

CREATE TABLE "quick_replies" (
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL PRIMARY KEY DESC,
  "options_json" TEXT NOT NULL CHECK ("options_json" IS NULL OR json_valid("options_json")),
  "selected_option_id" TEXT,
  "response_work_id" TEXT,
  CHECK (((json_type(options_json) = 'array') AND ((json_array_length(options_json) >= 2) AND (json_array_length(options_json) <= 4)))),
  CHECK (((selected_option_id IS NULL) = (response_work_id IS NULL))),
  UNIQUE (response_work_id),
  FOREIGN KEY (event_seq) REFERENCES messages(event_seq),
  FOREIGN KEY (response_work_id) REFERENCES work_items(work_id),
  FOREIGN KEY (session_id, event_seq) REFERENCES session_events(session_id, event_seq)
);

CREATE TABLE "research_contexts" (
  "work_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "context_sha256" TEXT NOT NULL,
  "packet_json" TEXT NOT NULL CHECK ("packet_json" IS NULL OR json_valid("packet_json")),
  PRIMARY KEY (work_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE,
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE,
  CHECK (context_sha256 IS NULL OR (typeof(context_sha256)='text' AND length(context_sha256)=64 AND context_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "research_delivery_contexts" (
  "delivery_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "verification_key" TEXT NOT NULL,
  PRIMARY KEY (delivery_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE
);

CREATE TABLE "research_signals" (
  "work_id" TEXT NOT NULL,
  "expires_at" DATETIME,
  PRIMARY KEY (work_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id)
);

CREATE TABLE "session_resources" (
  "session_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "resource_id" TEXT NOT NULL,
  "data_json" TEXT NOT NULL CHECK ("data_json" IS NULL OR json_valid("data_json")),
  PRIMARY KEY (session_id, kind, resource_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id)
);

CREATE TABLE "session_events" (
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  PRIMARY KEY (session_id, event_seq),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  FOREIGN KEY (event_seq) REFERENCES chat_events(event_seq)
);

CREATE TABLE "session_inventory_events" (
  "revision" INTEGER PRIMARY KEY AUTOINCREMENT,
  "session_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "operation" TEXT NOT NULL,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "session_settings" (
  "session_id" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "settings_json" TEXT NOT NULL DEFAULT ('{"followups": true}') CHECK ("settings_json" IS NULL OR json_valid("settings_json")),
  "kind" TEXT NOT NULL DEFAULT ('chat'),
  "parent_session_id" TEXT,
  "parent_event_seq" INTEGER,
  "pinned_at" DATETIME,
  "first_work_id" TEXT,
  "is_model_title_pending" INTEGER NOT NULL DEFAULT (false) CHECK (is_model_title_pending IN (0,1)),
  "is_primary" INTEGER NOT NULL DEFAULT (false) CHECK (is_primary IN (0,1)),
  "position" INTEGER,
  "research_generation" INTEGER NOT NULL DEFAULT (1),
  PRIMARY KEY (session_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  CHECK ((kind IN ('chat', 'app', 'side_chat'))),
  FOREIGN KEY (parent_session_id) REFERENCES session_settings(session_id),
  FOREIGN KEY (parent_event_seq) REFERENCES messages(event_seq),
  FOREIGN KEY (parent_session_id, parent_event_seq) REFERENCES session_events(session_id, event_seq),
  CHECK (((parent_session_id IS NOT NULL) OR (parent_event_seq IS NULL))),
  CHECK (((parent_session_id IS NULL) OR ((kind = 'side_chat') AND (parent_session_id <> session_id)))),
  CHECK (((NOT is_primary) OR (kind = 'chat'))),
  CHECK ((research_generation > 0))
);

CREATE TABLE "session_signals" (
  "signal_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  PRIMARY KEY (session_id, signal_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id)
);

CREATE TABLE "skill_policies" (
  "skill_id" TEXT NOT NULL,
  "is_enabled" INTEGER NOT NULL CHECK (is_enabled IN (0,1)),
  "grant_version" TEXT NOT NULL DEFAULT (''),
  "grants_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("grants_json" IS NULL OR json_valid("grants_json")) CHECK ("grants_json" IS NULL OR json_type("grants_json")='array'),
  "revision" INTEGER NOT NULL,
  CHECK ((skill_id <> '')),
  CHECK ((revision > 0)),
  CHECK (((grant_version <> '') OR (json_array_length(grants_json) = 0))),
  PRIMARY KEY (skill_id)
);

CREATE TABLE "stickers" (
  sticker_id TEXT PRIMARY KEY NOT NULL CHECK(length(sticker_id)=32 AND sticker_id NOT GLOB '*[^0-9a-f]*'),
  title TEXT NOT NULL,
  description TEXT NOT NULL,
  is_favorite INTEGER NOT NULL CHECK (is_favorite IN (0,1)),
  created_by TEXT NOT NULL CHECK(created_by IN ('user','assistant')),
  media_type TEXT NOT NULL CHECK(media_type IN ('image/png','image/jpeg','image/gif','image/webp')),
  width INTEGER NOT NULL CHECK(width>0),
  height INTEGER NOT NULL CHECK(height>0),
  is_animated INTEGER NOT NULL CHECK (is_animated IN (0,1)),
  content_sha256 TEXT NOT NULL UNIQUE CHECK(length(content_sha256)=64 AND content_sha256 NOT GLOB '*[^0-9a-f]*'),
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  deleted_at DATETIME,
  is_describing INTEGER NOT NULL CHECK (is_describing IN (0,1)),
  attempt_count INTEGER NOT NULL DEFAULT 0,
  next_attempt_at DATETIME,
  CHECK (content_sha256 IS NULL OR (typeof(content_sha256)='text' AND length(content_sha256)=64 AND content_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "job_inputs" (
  "job_id" TEXT NOT NULL,
  "session_id" TEXT NOT NULL,
  "body" TEXT NOT NULL,
  "interval_seconds" INTEGER NOT NULL DEFAULT (0),
  "status" TEXT NOT NULL,
  "kind" TEXT NOT NULL DEFAULT ('reminder'),
  "created_by_work_id" TEXT,
  "archived_at" DATETIME,
  "is_public_research" INTEGER NOT NULL DEFAULT (false) CHECK (is_public_research IN (0,1)),
  "delivery_expires_at" DATETIME,
  title TEXT NOT NULL DEFAULT '定时任务' CHECK(length(title) BETWEEN 1 AND 40),
  summary TEXT NOT NULL DEFAULT '' CHECK(length(summary)<=120),
  PRIMARY KEY (job_id),
  FOREIGN KEY (job_id) REFERENCES jobs(job_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  CHECK ((kind IN ('reminder', 'followup'))),
  FOREIGN KEY (created_by_work_id) REFERENCES work_items(work_id) ON DELETE SET NULL,
  CHECK (((archived_at IS NULL) OR (status = 'cancelled'))),
  CHECK (((NOT is_public_research) OR (kind = 'followup')))
);

CREATE TABLE "job_run_limits" (
  "job_id" TEXT NOT NULL,
  "max_runs" INTEGER NOT NULL,
  CHECK ((max_runs > 0)),
  PRIMARY KEY (job_id),
  FOREIGN KEY (job_id) REFERENCES job_inputs(job_id) ON DELETE CASCADE
);

CREATE TABLE "uploads" (
  upload_id TEXT PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  request_sha256 TEXT NOT NULL,
  kind TEXT NOT NULL,
  name TEXT NOT NULL,
  media_type TEXT NOT NULL,
  content_bytes INTEGER NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  has_thumbnail INTEGER NOT NULL CHECK (has_thumbnail IN (0,1)),
  duration_ms INTEGER NOT NULL,
  expires_at DATETIME NOT NULL,
  content BLOB,
  thumbnail BLOB,
  content_sha256 TEXT,
  is_consumed INTEGER NOT NULL DEFAULT 0 CHECK (is_consumed IN (0,1)),
  CHECK ((is_consumed = 0 AND content IS NOT NULL) OR (is_consumed = 1 AND content IS NULL AND thumbnail IS NULL)),
  CHECK (request_sha256 IS NULL OR (typeof(request_sha256)='text' AND length(request_sha256)=64 AND request_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (content_sha256 IS NULL OR (typeof(content_sha256)='text' AND length(content_sha256)=64 AND content_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "user_settings" (
  "singleton" INTEGER PRIMARY KEY CHECK (singleton = 1),
  "time_zone" TEXT NOT NULL DEFAULT 'UTC',
  "revision" INTEGER NOT NULL DEFAULT 0 CHECK (revision >= 0),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "video_imports" (
  "session_id" TEXT NOT NULL,
  "request_id" TEXT NOT NULL,
  "request_sha256" TEXT NOT NULL,
  "artifact_id" TEXT NOT NULL,
  "message_id" TEXT,
  CHECK ((octet_length(request_sha256) = 64)),
  PRIMARY KEY (session_id, request_id),
  FOREIGN KEY (message_id) REFERENCES messages(message_id),
  FOREIGN KEY (session_id, artifact_id) REFERENCES artifacts(session_id, artifact_id) ON DELETE CASCADE,
  CHECK (request_sha256 IS NULL OR (typeof(request_sha256)='text' AND length(request_sha256)=64 AND request_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "voice_incoming_calls" (
  incoming_id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  work_id TEXT NOT NULL REFERENCES work_items(work_id) ON DELETE CASCADE,
  effect_id TEXT NOT NULL UNIQUE,
  reason TEXT NOT NULL,
  body TEXT NOT NULL,
  status TEXT NOT NULL CHECK(status IN ('ringing','answered','declined','missed','cancelled','failed')),
  expires_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  ended_at DATETIME,
  call_id TEXT UNIQUE,
  CHECK ((status='ringing')=(ended_at IS NULL)),
  CHECK ((status='answered')=(call_id IS NOT NULL))
);

CREATE TABLE "voice_inputs" (
  call_id TEXT NOT NULL REFERENCES voice_transcripts(call_id) ON DELETE CASCADE,
  user_item_id TEXT NOT NULL,
  has_text INTEGER NOT NULL CHECK (has_text IN (0,1)),
  reserved_seq INTEGER UNIQUE,
  PRIMARY KEY(call_id,user_item_id)
);

CREATE TABLE "voice_pending_events" (
  arrival_seq INTEGER PRIMARY KEY,
  call_id TEXT NOT NULL REFERENCES voice_transcripts(call_id) ON DELETE CASCADE,
  user_item_id TEXT NOT NULL,
  response_id TEXT NOT NULL,
  event_json TEXT NOT NULL CHECK(json_valid(event_json))
);

CREATE TABLE "voice_received_events" (
  call_id TEXT NOT NULL REFERENCES voice_transcripts(call_id) ON DELETE CASCADE,
  event_id TEXT NOT NULL,
  PRIMARY KEY(call_id,event_id)
);

CREATE TABLE "voice_tasks" (
  call_id TEXT NOT NULL REFERENCES voice_transcripts(call_id) ON DELETE CASCADE,
  tool_call_id TEXT NOT NULL,
  task TEXT NOT NULL,
  work_id TEXT NOT NULL UNIQUE REFERENCES work_items(work_id) ON DELETE CASCADE,
  PRIMARY KEY(call_id,tool_call_id)
);

CREATE TABLE "voice_transcripts" (
  call_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  context_json TEXT NOT NULL,
  has_ended INTEGER NOT NULL DEFAULT 0 CHECK (has_ended IN (0,1)),
  CHECK (context_json IS NULL OR json_valid(context_json))
);

CREATE TABLE "voice_turns" (
  call_id TEXT NOT NULL REFERENCES voice_transcripts(call_id) ON DELETE CASCADE,
  item_id TEXT NOT NULL,
  response_id TEXT NOT NULL DEFAULT '',
  message_id TEXT NOT NULL UNIQUE REFERENCES messages(message_id) ON DELETE CASCADE,
  metadata_json TEXT NOT NULL,
  PRIMARY KEY(call_id,item_id),
  CHECK (metadata_json IS NULL OR json_valid(metadata_json))
);

CREATE TABLE "web_search_results" (
  query_sha256 TEXT PRIMARY KEY,
  expires_at DATETIME NOT NULL,
  results_json TEXT NOT NULL CHECK(json_valid(results_json)),
  CHECK (query_sha256 IS NULL OR (typeof(query_sha256)='text' AND length(query_sha256)=64 AND query_sha256 NOT GLOB '*[^0-9a-f]*'))
) WITHOUT ROWID;

CREATE TABLE "web_pages" (
  scope_id TEXT NOT NULL,
  page_sha256 TEXT NOT NULL,
  page_json TEXT NOT NULL CHECK(json_valid(page_json)),
  PRIMARY KEY(scope_id,page_sha256),
  CHECK (page_sha256 IS NULL OR (typeof(page_sha256)='text' AND length(page_sha256)=64 AND page_sha256 NOT GLOB '*[^0-9a-f]*'))
) WITHOUT ROWID;

CREATE TABLE "web_push_deliveries" (
  notification_id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(16)))),
  subscription_id TEXT NOT NULL REFERENCES web_push_subscriptions(subscription_id) ON DELETE CASCADE,
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  event_seq INTEGER REFERENCES messages(event_seq) ON DELETE CASCADE,
  approval_id TEXT REFERENCES approvals(approval_id) ON DELETE CASCADE,
  feed_work_id TEXT REFERENCES feed_runs(work_id) ON DELETE CASCADE,
  edition_slot_id TEXT,
  new_count INTEGER NOT NULL DEFAULT 0,
  expires_at DATETIME NOT NULL,
  next_attempt_at DATETIME NOT NULL DEFAULT (utc_now()),
  attempt_count INTEGER NOT NULL DEFAULT 0,
  lease_expires_at DATETIME,
  is_finished INTEGER NOT NULL DEFAULT 0 CHECK (is_finished IN (0,1)),
  UNIQUE(subscription_id,event_seq),
  UNIQUE(subscription_id,approval_id),
  UNIQUE(subscription_id,edition_slot_id),
  CHECK((event_seq IS NOT NULL)+(approval_id IS NOT NULL)+(feed_work_id IS NOT NULL)=1),
  CHECK((feed_work_id IS NULL AND edition_slot_id IS NULL AND new_count=0)
       OR (feed_work_id IS NOT NULL AND edition_slot_id IS NOT NULL AND new_count>0)),
  FOREIGN KEY(session_id,event_seq) REFERENCES session_events(session_id,event_seq) ON DELETE CASCADE
);

CREATE TABLE "web_push_subscriptions" (
  subscription_id TEXT PRIMARY KEY,
  endpoint TEXT NOT NULL UNIQUE,
  subscription_json TEXT NOT NULL,
  is_enabled INTEGER NOT NULL CHECK (is_enabled IN (0,1)),
  revision INTEGER NOT NULL DEFAULT 1,
  CHECK (subscription_json IS NULL OR json_valid(subscription_json))
);

CREATE TABLE "web_source_states" (
  source_id TEXT PRIMARY KEY,
  state_json TEXT NOT NULL CHECK(json_valid(state_json))
) WITHOUT ROWID;

CREATE TABLE "widgets" (
  widget_id TEXT PRIMARY KEY NOT NULL,
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind='html'),
  html TEXT NOT NULL CHECK (length(CAST(html AS BLOB)) BETWEEN 1 AND 1048576),
  display_text TEXT NOT NULL,
  fallback_text TEXT NOT NULL CHECK (length(fallback_text) BETWEEN 1 AND 120),
  state_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(state_json) AND json_type(state_json)='object' AND length(CAST(state_json AS BLOB))<=65536),
  revision INTEGER NOT NULL DEFAULT 0 CHECK (revision>=0),
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  updated_at DATETIME NOT NULL DEFAULT (utc_now())
);

CREATE TABLE "work_inputs" (
  "input_seq" INTEGER PRIMARY KEY AUTOINCREMENT,
  "request_id" TEXT NOT NULL,
  "work_id" TEXT NOT NULL,
  "text" TEXT NOT NULL,
  "accepted_at" DATETIME NOT NULL DEFAULT (utc_now()),
  sender_work_id TEXT,
  UNIQUE (request_id),
  FOREIGN KEY (work_id) REFERENCES work_items(work_id) ON DELETE CASCADE
);

CREATE TABLE "work_records" (
  work_id TEXT NOT NULL REFERENCES work_executions(work_id) ON DELETE CASCADE,
  domain TEXT NOT NULL,
  payload_json TEXT NOT NULL CHECK(json_valid(payload_json)),
  PRIMARY KEY(work_id,domain)
);

CREATE TABLE "watchers" (
  watcher_id TEXT NOT NULL PRIMARY KEY,
  created_by_work_id TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  prompt TEXT NOT NULL,
  trigger_kind TEXT NOT NULL CHECK(trigger_kind IN ('script','event')),
  match_text TEXT NOT NULL DEFAULT '',
  notification TEXT NOT NULL DEFAULT '',
  script_path TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  script_sha256 TEXT,
  authorization_sha256 TEXT,
  interval_seconds INTEGER NOT NULL DEFAULT 0,
  timeout_seconds INTEGER NOT NULL DEFAULT 0,
  is_enabled INTEGER NOT NULL DEFAULT 1 CHECK(is_enabled IN (0,1)),
  disabled_reason TEXT NOT NULL DEFAULT '',
  failure_count INTEGER NOT NULL DEFAULT 0,
  revision INTEGER NOT NULL DEFAULT 1,
  content BLOB,
  wake_work_id TEXT,
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  next_run_at DATETIME,
  last_run_at DATETIME,
  last_status TEXT NOT NULL DEFAULT '',
  CHECK(trigger_kind='event' OR (length(body)>0 AND script_sha256 IS NOT NULL AND length(script_sha256)=64
    AND authorization_sha256 IS NOT NULL AND length(authorization_sha256)=64 AND interval_seconds>=60 AND timeout_seconds BETWEEN 1 AND 120))
);

CREATE TABLE "watcher_runs" (
  run_seq INTEGER PRIMARY KEY AUTOINCREMENT,
  watcher_id TEXT NOT NULL REFERENCES watchers(watcher_id) ON DELETE CASCADE,
  started_at DATETIME NOT NULL,
  trigger_kind TEXT NOT NULL,
  status TEXT NOT NULL,
  exit_code INTEGER,
  duration_ms INTEGER NOT NULL,
  stderr TEXT NOT NULL,
  error_text TEXT NOT NULL
);

CREATE INDEX watcher_due ON watchers(next_run_at) WHERE is_enabled=1 AND trigger_kind='script';
CREATE INDEX watcher_session ON watchers(session_id,trigger_kind,is_enabled);
CREATE INDEX watcher_history ON watcher_runs(watcher_id,run_seq DESC);
