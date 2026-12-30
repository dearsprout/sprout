CREATE TEMP TABLE saved_approvals AS SELECT rowid AS original_rowid, approval_id, session_id, work_id, action_key, action_sha256, action_name, origin, summary, status, revision, created_at, expires_at, updated_at, decision, decided_at, consumed_at, dispatch_expires_at, category, scope_id, is_superseded_by_work_input, title, explanation FROM approvals;
DROP TABLE approvals;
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
INSERT INTO approvals(rowid, approval_id, session_id, work_id, action_key, action_sha256, action_name, origin, summary, status, revision, created_at, expires_at, updated_at, decision, decided_at, consumed_at, dispatch_expires_at, category, scope_id, is_superseded_by_work_input, title, explanation) SELECT * FROM saved_approvals;
DROP TABLE saved_approvals;

CREATE TEMP TABLE saved_avatar_state AS SELECT rowid AS original_rowid, singleton, active_asset_stem, image_path, dark_image_path, chat_theme_color, chat_theme_color_override, revision, updated_at FROM avatar_state;
DROP TABLE avatar_state;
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
INSERT INTO avatar_state(rowid, singleton, active_asset_stem, image_path, dark_image_path, chat_theme_color, chat_theme_color_override, revision, updated_at)
SELECT * FROM saved_avatar_state;
DROP TABLE saved_avatar_state;

CREATE TEMP TABLE saved_job_inputs AS SELECT rowid AS original_rowid, job_id, session_id, body, interval_seconds, status, kind, created_by_work_id, archived_at, is_public_research, delivery_expires_at, title, summary FROM job_inputs;
DROP TABLE job_inputs;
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
INSERT INTO job_inputs(rowid, job_id, session_id, body, interval_seconds, status, kind, created_by_work_id, archived_at, is_public_research, delivery_expires_at, title, summary)
SELECT * FROM saved_job_inputs;
DROP TABLE saved_job_inputs;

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

INSERT INTO watchers(watcher_id,session_id,name,prompt,trigger_kind,match_text,notification)
SELECT resource_id,session_id,coalesce(nullif(data_json->>'name',''),resource_id),
  coalesce(data_json->>'prompt',data_json->>'notification',''),'event',
  coalesce(nullif(data_json->>'match',''),data_json->>'pattern',''),coalesce(data_json->>'notification','')
FROM session_resources WHERE kind='hook';
DELETE FROM session_resources WHERE kind='hook';
UPDATE job_inputs SET title='定时任务' WHERE title='预定任务';
