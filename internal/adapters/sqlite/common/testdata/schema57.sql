-- Version 57 definitions replaced in version 58. Other tables are unchanged.
CREATE TABLE "context_items" (
  "context_item_id" INTEGER PRIMARY KEY AUTOINCREMENT,
  "agent_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "kind" TEXT NOT NULL CHECK ("kind" IN ('message','tool_call','tool_output','summary','context','system')),
  "message_id" TEXT,
  "tool_call_id" INTEGER,
  "tool_output_id" INTEGER,
  "role" TEXT CHECK ("role" IN ('system','developer','user','assistant','tool')),
  "tool_execution_id" TEXT,
  "tool_name" TEXT,
  "is_successful" INTEGER CHECK (is_successful IN (0,1)),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  UNIQUE (agent_id, event_seq),
  FOREIGN KEY (message_id) REFERENCES messages(message_id),
  FOREIGN KEY (tool_call_id) REFERENCES tool_calls(tool_call_id),
  FOREIGN KEY (tool_output_id) REFERENCES tool_outputs(tool_output_id),
  CHECK (tool_execution_id IS NULL OR (typeof(tool_execution_id)='text' AND length(tool_execution_id)=64 AND tool_execution_id NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "avatar_state" (
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "active_asset_stem" TEXT NOT NULL DEFAULT (''),
  "image_path" TEXT NOT NULL DEFAULT (''),
  "dark_image_path" TEXT,
  "chat_theme_color" TEXT,
  "chat_theme_color_override" TEXT,
  "static_frame_paths_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("static_frame_paths_json" IS NULL OR json_valid("static_frame_paths_json")) CHECK ("static_frame_paths_json" IS NULL OR json_type("static_frame_paths_json")='array'),
  "video_variants_json" TEXT NOT NULL DEFAULT ('{}'),
  "dark_video_variants_json" TEXT NOT NULL DEFAULT ('{}'),
  "video_variant_repair_json" TEXT NOT NULL DEFAULT ('{}'),
  "dark_video_variant_repair_json" TEXT NOT NULL DEFAULT ('{}'),
  "revision" INTEGER NOT NULL DEFAULT (0),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "image_variant_assets_json" TEXT NOT NULL DEFAULT ('{"assets":[]}'),
  "avatar_asset_repair_json" TEXT NOT NULL DEFAULT ('{"repairs":[]}'),
  "choreography_profile_json" TEXT,
  "finalization_id" TEXT,
  "advanced_avatar_variants_json" TEXT NOT NULL DEFAULT ('{}'),
  "avatar_visual_metadata_json" TEXT,
  CHECK (video_variants_json IS NULL OR json_valid(video_variants_json)),
  CHECK (dark_video_variants_json IS NULL OR json_valid(dark_video_variants_json)),
  CHECK (video_variant_repair_json IS NULL OR json_valid(video_variant_repair_json)),
  CHECK (dark_video_variant_repair_json IS NULL OR json_valid(dark_video_variant_repair_json)),
  CHECK (image_variant_assets_json IS NULL OR json_valid(image_variant_assets_json)),
  CHECK (avatar_asset_repair_json IS NULL OR json_valid(avatar_asset_repair_json)),
  CHECK (choreography_profile_json IS NULL OR json_valid(choreography_profile_json)),
  CHECK (advanced_avatar_variants_json IS NULL OR json_valid(advanced_avatar_variants_json)),
  CHECK (avatar_visual_metadata_json IS NULL OR json_valid(avatar_visual_metadata_json))
);

CREATE TABLE "tool_calls" (
  "tool_call_id" INTEGER PRIMARY KEY AUTOINCREMENT,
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
  "tool_output_id" INTEGER PRIMARY KEY AUTOINCREMENT,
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

CREATE TABLE "jobs" (
  "job_id" TEXT NOT NULL,
  "schedule_kind" TEXT NOT NULL,
  "enabled" INTEGER NOT NULL DEFAULT (true) CHECK (enabled IN (0,1)),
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

CREATE TABLE "approval_summaries" (
  approval_id TEXT PRIMARY KEY NOT NULL REFERENCES approvals(approval_id) ON DELETE CASCADE,
  is_backfill INTEGER NOT NULL DEFAULT 0 CHECK (is_backfill IN (0,1)),
  attempt_count INTEGER NOT NULL DEFAULT 0,
  lease_token TEXT,
  lease_expires_at DATETIME
);

CREATE TABLE "mailbox_settings" (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  settings_json TEXT NOT NULL CHECK(json_valid(settings_json)),
  credential_key TEXT NOT NULL,
  revision TEXT NOT NULL,
  status TEXT NOT NULL,
  delivery_status TEXT NOT NULL DEFAULT '',
  error_code TEXT NOT NULL DEFAULT '',
  uid_validity INTEGER NOT NULL CHECK(uid_validity>0),
  next_uid INTEGER NOT NULL CHECK(next_uid>0),
  synced_at DATETIME
);

CREATE TABLE "feed_post_tombstones" (
  "post_id" TEXT NOT NULL,
  "deleted_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (post_id)
);

CREATE TABLE "feed_schedule" (
  "is_edition_notification_enabled" INTEGER NOT NULL DEFAULT 1 CHECK (is_edition_notification_enabled IN (0,1)),
  singleton INTEGER NOT NULL PRIMARY KEY DESC DEFAULT 1 CHECK (singleton = 1),
  "enabled" INTEGER NOT NULL DEFAULT (true) CHECK (enabled IN (0,1)),
  "local_time" TEXT NOT NULL DEFAULT ('09:00'),
  "time_zone" TEXT NOT NULL DEFAULT ('UTC'),
  "revision" INTEGER NOT NULL DEFAULT (0),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "policy" TEXT NOT NULL DEFAULT ('system'),
  CHECK ((local_time REGEXP '^([01][0-9]|2[0-3]):[0-5][0-9]$')),
  CHECK ((policy IN ('activity', 'system')))
);

CREATE TABLE "idea_reconciliations" (
  "reconciliation_id" INTEGER PRIMARY KEY AUTOINCREMENT,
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

CREATE TABLE "input_stickers" (
  request_id TEXT PRIMARY KEY NOT NULL REFERENCES work_inputs(request_id) ON DELETE CASCADE,
  sticker_id TEXT NOT NULL REFERENCES stickers(sticker_id),
  original_text TEXT NOT NULL
);

CREATE TABLE "ios_capabilities" (
  installation_id TEXT NOT NULL REFERENCES ios_installations(installation_id) ON DELETE CASCADE,
  capability_id TEXT NOT NULL CHECK(capability_id IN ('calendar','reminders','maps')),
  authorization TEXT NOT NULL CHECK(authorization IN ('authorized','notDetermined','denied','restricted')),
  enabled INTEGER NOT NULL CHECK (enabled IN (0,1)),
  updated_at DATETIME NOT NULL DEFAULT (utc_now()),
  generated_at DATETIME,
  synced_at DATETIME,
  snapshot_json TEXT CHECK(snapshot_json IS NULL OR (enabled AND authorization='authorized' AND capability_id<>'maps' AND json_valid(snapshot_json))),
  PRIMARY KEY(installation_id,capability_id)
);

CREATE TABLE "ios_notification_settings" (
  "installation_id" TEXT NOT NULL,
  "enabled" INTEGER NOT NULL DEFAULT (false) CHECK (enabled IN (0,1)),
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

CREATE TABLE "permission_website_catalog" (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  enabled INTEGER NOT NULL CHECK (enabled IN (0,1)),
  catalog_json TEXT NOT NULL CHECK(json_valid(catalog_json))
);

CREATE TABLE "permission_website_defaults" (
  rule_id TEXT PRIMARY KEY,
  origin TEXT NOT NULL UNIQUE,
  includes_subdomains INTEGER NOT NULL CHECK (includes_subdomains IN (0,1)),
  version TEXT NOT NULL
);

CREATE TABLE "retired_sessions" (
  "session_id" TEXT NOT NULL,
  "deleted_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (session_id)
);

CREATE TABLE "skill_policies" (
  "skill_id" TEXT NOT NULL,
  "enabled" INTEGER NOT NULL CHECK (enabled IN (0,1)),
  "grant_version" TEXT NOT NULL DEFAULT (''),
  "grants_json" TEXT NOT NULL DEFAULT ('[]') CHECK ("grants_json" IS NULL OR json_valid("grants_json")) CHECK ("grants_json" IS NULL OR json_type("grants_json")='array'),
  "revision" INTEGER NOT NULL,
  CHECK ((skill_id <> '')),
  CHECK ((revision > 0)),
  CHECK (((grant_version <> '') OR (json_array_length(grants_json) = 0))),
  PRIMARY KEY (skill_id)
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
  title TEXT NOT NULL DEFAULT '预定任务' CHECK(length(title) BETWEEN 1 AND 40),
  summary TEXT NOT NULL DEFAULT '' CHECK(length(summary)<=120),
  PRIMARY KEY (job_id),
  FOREIGN KEY (job_id) REFERENCES jobs(job_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  CHECK ((kind IN ('reminder', 'followup'))),
  FOREIGN KEY (created_by_work_id) REFERENCES work_items(work_id) ON DELETE SET NULL,
  CHECK (((archived_at IS NULL) OR (status = 'cancelled'))),
  CHECK (((NOT is_public_research) OR (kind = 'followup')))
);

CREATE TABLE "voice_incoming_calls" (
  incoming_id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-a' || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  work_id TEXT NOT NULL REFERENCES work_items(work_id) ON DELETE CASCADE,
  effect_id TEXT NOT NULL UNIQUE,
  reason TEXT NOT NULL,
  content TEXT NOT NULL,
  status TEXT NOT NULL CHECK(status IN ('ringing','answered','declined','missed','cancelled','failed')),
  expires_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL DEFAULT (utc_now()),
  ended_at DATETIME,
  call_id TEXT UNIQUE,
  CHECK ((status='ringing')=(ended_at IS NULL)),
  CHECK ((status='answered')=(call_id IS NOT NULL))
);

CREATE TABLE "web_push_subscriptions" (
  subscription_id TEXT PRIMARY KEY,
  endpoint TEXT NOT NULL UNIQUE,
  subscription_json TEXT NOT NULL,
  enabled INTEGER NOT NULL CHECK (enabled IN (0,1)),
  revision INTEGER NOT NULL DEFAULT 1,
  CHECK (subscription_json IS NULL OR json_valid(subscription_json))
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
  CHECK ((((category = 'websites') AND (scope_id = '')) OR ((category = 'exec') AND (scope_id = 'exec') AND (action_name = 'process.exec') AND (decision IS NULL OR decision IN ('allow_once','deny'))) OR ((category='instance') AND (action_name IN ('sprout.set_config','sprout.restart','sprout.apply_update','permission.preapprove','setup.set_model','setup.install','setup.set_https')) AND origin='local' AND scope_id=action_name AND (decision IS NULL OR decision IN ('allow_once','deny'))) OR ((category = 'connectors') AND (scope_id REGEXP '^[0-9a-f]{32}$')))),
  FOREIGN KEY (website_origin) REFERENCES permission_sites(origin),
  CHECK (action_sha256 IS NULL OR (typeof(action_sha256)='text' AND length(action_sha256)=64 AND action_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "message_deletions" (
  "session_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "deleted_at" DATETIME NOT NULL DEFAULT (utc_now()),
  PRIMARY KEY (session_id, event_seq),
  FOREIGN KEY (event_seq) REFERENCES messages(event_seq),
  FOREIGN KEY (session_id, event_seq) REFERENCES session_events(session_id, event_seq)
);

CREATE TABLE "goal_deletions" (
  "session_id" TEXT NOT NULL,
  "goal_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "source" TEXT NOT NULL,
  CHECK ((revision > 0)),
  CHECK ((source IN ('user_goal', 'assistant_tracking'))),
  PRIMARY KEY (session_id, goal_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE
);

CREATE TABLE "sessions" (
  "session_id" TEXT NOT NULL,
  "root_request_id" TEXT,
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "updated_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "archived_at" DATETIME,
  PRIMARY KEY (session_id),
  FOREIGN KEY (root_request_id) REFERENCES work_requests(request_id)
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
  CHECK ((status IN ('active', 'paused', 'completed', 'archived'))),
  CHECK ((revision > 0)),
  PRIMARY KEY (session_id, goal_id),
  FOREIGN KEY (session_id) REFERENCES sessions(session_id),
  CHECK ((source IN ('user_goal', 'assistant_tracking'))),
  CHECK (((tracking_key IS NULL) OR (source = 'assistant_tracking'))),
  CHECK ((parent_goal_id <> goal_id)),
  FOREIGN KEY (session_id, parent_goal_id) REFERENCES goals(session_id, goal_id)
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
  CHECK ((("position" >= 0) AND ("position" <= 3))),
  PRIMARY KEY (post_id),
  UNIQUE (batch_id, "position"),
  FOREIGN KEY (batch_id) REFERENCES feed_continuation_batches(batch_id) ON DELETE CASCADE,
  CHECK (((normalized_source_url IS NULL) = (body_sha256 IS NULL))),
  CHECK ((json_type(editorial_json) = 'object')),
  CHECK (story_sha256 IS NULL OR (typeof(story_sha256)='text' AND length(story_sha256)=64 AND story_sha256 NOT GLOB '*[^0-9a-f]*')),
  CHECK (body_sha256 IS NULL OR (typeof(body_sha256)='text' AND length(body_sha256)=64 AND body_sha256 NOT GLOB '*[^0-9a-f]*'))
);

CREATE TABLE "messages" (
  "message_id" TEXT NOT NULL,
  "event_seq" INTEGER NOT NULL,
  "role" TEXT NOT NULL CHECK ("role" IN ('system','developer','user','assistant','tool')),
  "created_at" DATETIME NOT NULL DEFAULT (utc_now()),
  "body" TEXT,
  PRIMARY KEY (message_id),
  UNIQUE (event_seq),
  FOREIGN KEY (event_seq) REFERENCES chat_events(event_seq)
);
