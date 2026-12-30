CREATE UNIQUE INDEX external_threads_unique_session_runtime ON external_threads(session_id,runtime_id) WHERE is_bound=1;

CREATE INDEX external_threads_by_retired_time ON external_threads(updated_at) WHERE is_bound=0;

CREATE INDEX run_events_by_work_events ON run_events(work_id,event_seq);

CREATE INDEX run_cursors_by_work_id ON run_cursors(work_id);

CREATE INDEX "work_items_by_ready_queue" ON work_items (status, priority DESC, created_at, work_id);

CREATE INDEX "work_items_by_session_creation" ON work_items (session_id, created_at, work_id);

CREATE INDEX "work_items_by_active_session" ON work_items (session_id) WHERE (status IN ('queued', 'running'));

CREATE INDEX "work_items_by_session_update" ON work_items (session_id, updated_at DESC, work_id DESC);

CREATE INDEX "jobs_by_due_time" ON jobs (next_run_at) WHERE is_enabled;

CREATE INDEX "deliveries_by_pending_attempt" ON deliveries (next_attempt_at) WHERE (status = 'pending');

CREATE INDEX "deliveries_by_pending_job" ON deliveries (job_id) WHERE (status = 'pending');

CREATE INDEX "deliveries_by_pending_creation" ON deliveries (created_at, delivery_id) WHERE (status = 'pending');

CREATE INDEX "job_runs_by_request_id" ON job_runs (request_id) WHERE (request_id IS NOT NULL);

CREATE INDEX activity_events_by_session_replay ON activity_events(session_id,event_seq);

CREATE INDEX activity_events_by_thread_id ON activity_events(thread_id) WHERE thread_id IS NOT NULL;

CREATE INDEX activity_threads_by_global_page ON activity_threads(created_at DESC,thread_id DESC);

CREATE INDEX activity_actions_by_pending_summaries ON activity_actions(thread_id,position) WHERE summary_status='pending';

CREATE INDEX "activity_threads_by_session_page" ON activity_threads (session_id, created_at DESC, thread_id DESC);

CREATE INDEX approvals_by_deadline ON approvals(
 CASE WHEN status='pending' THEN expires_at ELSE dispatch_expires_at END
) WHERE status IN ('pending','approved');

CREATE UNIQUE INDEX activity_events_unique_expired_approval ON activity_events(expired_approval_id) WHERE expired_approval_id IS NOT NULL;

CREATE INDEX approvals_by_global_page ON approvals(created_at DESC,approval_id DESC);

CREATE INDEX approvals_by_pending_page ON approvals(created_at,approval_id) WHERE status='pending';

CREATE INDEX artifacts_by_content_sha256 ON artifacts(content_sha256) WHERE deleted_at IS NULL AND content_sha256 IS NOT NULL;

CREATE INDEX avatar_candidates_by_session_sequence ON avatar_candidates(session_id,candidate_seq DESC);

CREATE INDEX browser_runs_by_global_page ON browser_runs(
 (status IN ('starting','ready','waiting_for_user')) DESC,updated_at DESC,session_id DESC,browser_run_id DESC
);

CREATE INDEX "connector_research_sources_by_owner_expiry" ON connector_research_sources (session_id, research_generation, expires_at);

CREATE INDEX "connector_sync_accounts_by_due_time" ON connector_sync_accounts (next_due_at) WHERE ((lease_token IS NULL) AND (last_outcome <> 'outcome_unknown'));

CREATE INDEX "connector_sync_accounts_by_expired_lease" ON connector_sync_accounts (lease_expires_at) WHERE (lease_token IS NOT NULL);

CREATE INDEX "connector_sync_observations_by_expiry" ON connector_sync_observations (expires_at);

CREATE UNIQUE INDEX "app_schedule_runs_unique_running_schedule" ON app_schedule_runs (app_id, schedule_id) WHERE (status = 'running');

CREATE INDEX "app_schedule_runs_by_running_expiry" ON app_schedule_runs (lease_expires_at) WHERE (status = 'running');

CREATE INDEX "app_schedules_by_due_time" ON app_schedules (next_run_at, app_id, schedule_id) WHERE ((status = 'active') AND (next_run_at IS NOT NULL));

CREATE UNIQUE INDEX "feed_runs_unique_brief_revision" ON feed_runs (prompt_revision) WHERE (trigger_kind = 'brief_changed');

CREATE INDEX "feed_events_by_discussion_message" ON feed_events (discussion_session_id, discussion_message_id) WHERE ((kind = 'discussion_recorded') AND (discussion_message_id IS NOT NULL));

CREATE INDEX "feed_events_by_discussion_post" ON feed_events (post_id) WHERE (kind = 'discussion_recorded');

CREATE INDEX "feed_events_by_order_revision" ON feed_events (revision) WHERE (kind IN ('post_published', 'post_deleted', 'order_changed'));

CREATE INDEX "feed_events_by_reorder_revision" ON feed_events (revision) WHERE (kind = 'order_changed');

CREATE INDEX "feed_post_reads_by_seen_at" ON feed_post_reads (seen_at DESC);

CREATE INDEX "feed_posts_by_display_order" ON feed_posts (COALESCE(sort_at, published_at) DESC, COALESCE(sort_post_id, post_id) DESC);

CREATE INDEX "feed_posts_by_publication" ON feed_posts (published_at DESC, post_id DESC);

CREATE INDEX "feed_reading_views_by_expiry" ON feed_reading_views (expires_at);

CREATE INDEX "feed_schedule_slots_by_recent_slots" ON feed_schedule_slots (opens_at DESC, slot_id);

CREATE INDEX "feed_schedule_slots_by_waiting_expiry" ON feed_schedule_slots (closes_at) WHERE (status = 'waiting');

CREATE UNIQUE INDEX "feed_events_unique_shared_post" ON feed_events (post_id) WHERE (kind = 'share_recorded');

CREATE UNIQUE INDEX "feed_runs_unique_visit_date" ON feed_runs (visit_date) WHERE (visit_date IS NOT NULL);

CREATE INDEX "feed_visits_by_visited_at" ON feed_visits (visited_at DESC);

CREATE UNIQUE INDEX "feed_continuation_batches_unique_active_batch" ON feed_continuation_batches ((true)) WHERE (finished_at IS NULL);

CREATE UNIQUE INDEX "feed_continuation_receipts_unique_batch_story" ON feed_continuation_receipts (batch_id, story_sha256) WHERE (story_sha256 IS NOT NULL);

CREATE INDEX feed_continuation_receipts_by_source_body ON feed_continuation_receipts(normalized_source_url,body_sha256) WHERE normalized_source_url IS NOT NULL;

CREATE INDEX goals_by_tracking_key ON goals (session_id,tracking_key) WHERE tracking_key IS NOT NULL;

CREATE INDEX voice_incoming_calls_by_work_id ON voice_incoming_calls(work_id);

CREATE INDEX mailbox_messages_by_pending_messages ON mailbox_messages(status,source,message_seq);

CREATE INDEX mailbox_runs_by_started_at ON mailbox_runs(started_at);

CREATE INDEX mailbox_messages_by_thread_page ON mailbox_messages(thread_id,message_seq);

CREATE INDEX uploads_by_pending_expiry
    ON uploads(expires_at) WHERE is_consumed=0;

CREATE INDEX "ideas_by_active_owner" ON ideas (owner_session_id, created_at DESC) WHERE is_active;

CREATE INDEX preapprovals_by_work_target ON preapprovals(work_id,target_sha256);

CREATE INDEX "process_controls_by_work_id" ON process_controls (work_id);

CREATE INDEX "process_receipts_by_pending_work" ON process_receipts (work_id) WHERE (status = 'pending');

CREATE INDEX "process_receipts_by_pending_stops" ON process_receipts (stop_requested_at, action_id) WHERE ((stop_reason IS NOT NULL) AND (stop_confirmed_at IS NULL));

CREATE UNIQUE INDEX "session_settings_unique_primary_session" ON session_settings (is_primary) WHERE is_primary;

CREATE UNIQUE INDEX voice_incoming_calls_unique_ringing_call ON voice_incoming_calls(status) WHERE status='ringing';

CREATE UNIQUE INDEX "artifacts_unique_active_path" ON artifacts (session_id, path) WHERE (deleted_at IS NULL);

CREATE INDEX "alarms_by_installation_id" ON alarms (installation_id, alarm_id);

CREATE INDEX "artifacts_by_session_page" ON artifacts (session_id, modified_at DESC, artifact_id) WHERE (deleted_at IS NULL);

CREATE INDEX "artifact_writes_by_work_sequence" ON artifact_writes (work_id, write_seq);

CREATE INDEX "browser_grants_by_origin" ON browser_grants (origin);

CREATE INDEX "browser_runs_by_active_status" ON browser_runs (status) WHERE (status IN ('starting', 'ready', 'waiting_for_user'));

CREATE INDEX "browser_runs_by_work_creation" ON browser_runs (session_id, work_id, created_at DESC, browser_run_id DESC) WHERE (work_id IS NOT NULL);

CREATE INDEX "browser_runs_by_session_update" ON browser_runs (session_id, updated_at DESC, browser_run_id);

CREATE INDEX "goals_by_parent_goal_id" ON goals (session_id, parent_goal_id) WHERE (parent_goal_id IS NOT NULL);

CREATE UNIQUE INDEX "goal_entries_unique_creation_entry" ON goal_entries (session_id, goal_id) WHERE (kind = 'created');

CREATE INDEX "goals_by_session_update" ON goals (session_id, updated_at DESC, goal_id);

CREATE INDEX "goal_entries_by_timeline" ON goal_entries (session_id, goal_id, created_at DESC, entry_id DESC);

CREATE INDEX idea_executions_by_recent_executions ON idea_executions(session_id,idea_id,created_at DESC);

CREATE UNIQUE INDEX "ios_notification_settings_unique_device_token" ON ios_notification_settings (device_token) WHERE (device_token IS NOT NULL);

CREATE INDEX "ios_notifications_by_pending_installation" ON ios_notifications (installation_id) WHERE (status = 'pending');

CREATE INDEX "approvals_by_pending_work" ON approvals (work_id, expires_at) WHERE (status = 'pending');

CREATE INDEX "ios_notifications_by_pending_attempt" ON ios_notifications (next_attempt_at, created_at, notification_id) WHERE (status IN ('pending', 'sending'));

CREATE INDEX "approvals_by_session_page" ON approvals (session_id, created_at DESC, approval_id DESC);

CREATE INDEX "job_inputs_by_creator" ON job_inputs (session_id, created_by_work_id) WHERE (created_by_work_id IS NOT NULL);

CREATE INDEX stickers_by_pending_attempt ON stickers(next_attempt_at) WHERE is_describing=1 AND deleted_at IS NULL;

CREATE INDEX stickers_by_recent_stickers ON stickers(created_at DESC,sticker_id) WHERE deleted_at IS NULL;

CREATE INDEX voice_pending_events_by_input_arrival
    ON voice_pending_events(call_id,user_item_id,arrival_seq);

CREATE INDEX web_search_results_by_expiry ON web_search_results(expires_at);

CREATE INDEX web_push_deliveries_by_pending_attempt ON web_push_deliveries(next_attempt_at) WHERE is_finished=0;

CREATE INDEX widgets_by_session_id ON widgets(session_id);

CREATE INDEX "work_inputs_by_work_sequence" ON work_inputs (work_id, input_seq);

CREATE UNIQUE INDEX job_runs_unique_scheduled_millisecond ON job_runs(job_id,substr(scheduled_at,1,23));

CREATE TRIGGER sessions_advance_research_on_archive AFTER UPDATE OF archived_at ON sessions
WHEN NEW.archived_at IS NOT OLD.archived_at BEGIN
    UPDATE session_settings SET research_generation=research_generation+1 WHERE session_id=NEW.session_id;
END;

CREATE TRIGGER avatar_candidates_queue_cleanup_on_delete
BEFORE DELETE ON avatar_candidates
BEGIN
    INSERT OR IGNORE INTO avatar_cleanup_tasks VALUES(OLD.candidate_id);
    UPDATE avatar_state SET revision=revision+1,updated_at=utc_now()
    WHERE singleton IN (SELECT singleton FROM avatar_job WHERE candidate_id=OLD.candidate_id);
END;

CREATE TRIGGER artifacts_remove_avatar_on_delete
AFTER UPDATE OF deleted_at ON artifacts WHEN NEW.deleted_at IS NOT NULL
BEGIN
    DELETE FROM avatar_candidates WHERE session_id=NEW.session_id AND artifact_id=NEW.artifact_id;
END;

CREATE TRIGGER session_settings_clear_position_on_pin_change AFTER UPDATE OF pinned_at ON session_settings
WHEN NEW.pinned_at IS NOT OLD.pinned_at BEGIN
    UPDATE session_settings SET position=NULL WHERE session_id=NEW.session_id;
END;

CREATE TRIGGER connector_research_sources_protect_evidence BEFORE UPDATE ON connector_research_sources
WHEN NEW.source_id IS NOT OLD.source_id
    OR NEW.session_id IS NOT OLD.session_id
    OR NEW.research_generation IS NOT OLD.research_generation
    OR NEW.connector_id IS NOT OLD.connector_id
    OR NEW.account_id IS NOT OLD.account_id
    OR NEW.generation IS NOT OLD.generation
    OR NEW.plan_sha256 IS NOT OLD.plan_sha256
    OR NEW.method_id IS NOT OLD.method_id
    OR NEW.observation_id IS NOT OLD.observation_id
    OR NOT json_equal(NEW.source_json,OLD.source_json)
    OR NOT json_equal(NEW.protected_evidence_json,OLD.protected_evidence_json)
    OR NEW.observed_at IS NOT OLD.observed_at BEGIN
    SELECT RAISE(ABORT,'connector research evidence is immutable');
END;

CREATE TRIGGER sessions_unbind_threads_on_archive AFTER UPDATE OF archived_at ON sessions
WHEN OLD.archived_at IS NOT NEW.archived_at BEGIN
 UPDATE external_threads SET is_bound=0 WHERE session_id=OLD.session_id;
END;

CREATE TRIGGER sessions_release_threads_on_delete AFTER DELETE ON sessions BEGIN
 UPDATE external_threads SET session_id=NULL,run_id='',checkpoint_json=NULL,is_bound=0 WHERE session_id=OLD.session_id;
END;

CREATE TRIGGER messages_unbind_threads_on_edit AFTER UPDATE OF body,role ON messages
WHEN OLD.body IS NOT NEW.body OR OLD.role<>NEW.role BEGIN
 UPDATE external_threads SET is_bound=0 WHERE is_bound=1 AND session_id IN (
  SELECT session_id FROM session_events WHERE event_seq=OLD.event_seq
  UNION ALL SELECT session_id FROM session_settings WHERE parent_event_seq>=OLD.event_seq
   AND parent_session_id IN (SELECT session_id FROM session_events WHERE event_seq=OLD.event_seq))
 AND (OLD.event_seq <= (SELECT max(value) FROM json_each(checkpoint_json,'$.Seen'))
  OR (SELECT payload_json->>'workId' FROM chat_events WHERE event_seq=OLD.event_seq) IN (run_id,checkpoint_json->>'RunID'));
END;

CREATE TRIGGER messages_unbind_threads_on_delete BEFORE DELETE ON messages BEGIN
 UPDATE external_threads SET is_bound=0 WHERE is_bound=1 AND session_id IN (
  SELECT session_id FROM session_events WHERE event_seq=OLD.event_seq
  UNION ALL SELECT session_id FROM session_settings WHERE parent_event_seq>=OLD.event_seq
   AND parent_session_id IN (SELECT session_id FROM session_events WHERE event_seq=OLD.event_seq));
END;

CREATE TRIGGER idea_completion_receipts_protect_receipt BEFORE UPDATE ON idea_completion_receipts
WHEN NEW.execution_id IS NOT OLD.execution_id
    OR NOT json_equal(NEW.receipt_json,OLD.receipt_json)
    OR NEW.created_at IS NOT OLD.created_at BEGIN
    SELECT RAISE(ABORT,'idea completion evidence is immutable');
END;

CREATE TRIGGER goal_transitions_protect_transition BEFORE UPDATE ON goal_transitions
 BEGIN SELECT RAISE(ABORT, 'maintenance evidence is immutable'); END;

CREATE TRIGGER idea_reconciliations_protect_reconciliation BEFORE UPDATE ON idea_reconciliations BEGIN SELECT RAISE(ABORT, 'maintenance evidence is immutable'); END;

CREATE TRIGGER approvals_notify_update AFTER UPDATE ON approvals BEGIN
 INSERT INTO activity_events(session_id,payload_json)
 VALUES(NEW.session_id,json_object('kind','approval.updated','approval_id',NEW.approval_id));
END;

CREATE TRIGGER approvals_notify_insert AFTER INSERT ON approvals BEGIN
 INSERT INTO activity_events(session_id,payload_json)
 VALUES(NEW.session_id,json_object('kind','approval.updated','approval_id',NEW.approval_id));
END;

CREATE TRIGGER browser_runs_notify_update AFTER UPDATE ON browser_runs
WHEN NEW.revision<>OLD.revision OR NEW.work_id IS NOT OLD.work_id
 OR (NEW.latest_screenshot_json IS NULL)<>(OLD.latest_screenshot_json IS NULL) BEGIN
 INSERT INTO activity_events(session_id,payload_json)
 VALUES(NEW.session_id,json_object('kind','browser.updated','run_id',NEW.browser_run_id));
END;

CREATE TRIGGER browser_runs_notify_insert AFTER INSERT ON browser_runs BEGIN
 INSERT INTO activity_events(session_id,payload_json)
 VALUES(NEW.session_id,json_object('kind','browser.updated','run_id',NEW.browser_run_id));
END;

CREATE TRIGGER sessions_notify_archive AFTER UPDATE OF archived_at ON sessions
WHEN OLD.archived_at IS NOT NEW.archived_at BEGIN
 INSERT INTO activity_events(session_id,payload_json) VALUES(NEW.session_id,json_object('kind','session.archive_changed'));
END;

CREATE TRIGGER sessions_notify_delete AFTER DELETE ON sessions BEGIN
 INSERT INTO activity_events(payload_json) VALUES(json_object('kind','session.deleted','session_id',OLD.session_id));
END;

CREATE TRIGGER session_settings_notify_title AFTER UPDATE OF title ON session_settings
WHEN NEW.title<>OLD.title BEGIN
 INSERT INTO activity_events(session_id,payload_json) VALUES(NEW.session_id,json_object('kind','session.renamed'));
END;

CREATE TRIGGER ideas_protect_content BEFORE UPDATE ON ideas
WHEN NEW.idea_id IS NOT OLD.idea_id
    OR NEW.owner_session_id IS NOT OLD.owner_session_id
    OR NEW.idea_key IS NOT OLD.idea_key
    OR NOT json_equal(NEW.summary_json,OLD.summary_json)
    OR NOT json_equal(NEW.detail_json,OLD.detail_json)
    OR NOT json_equal(NEW.sections_json,OLD.sections_json)
    OR NOT json_equal(NEW.source_refs_json,OLD.source_refs_json)
    OR NEW.created_at IS NOT OLD.created_at
    OR NOT json_equal(NEW.build_spec_json,OLD.build_spec_json)
    OR NOT json_equal(NEW.source_context_json,OLD.source_context_json)
    OR NOT json_equal(NEW.public_sources_json,OLD.public_sources_json)
    OR NOT json_equal(NEW.connector_sources_json,OLD.connector_sources_json)
    OR NOT json_equal(NEW.capability_research_json,OLD.capability_research_json)
    OR NOT json_equal(NEW.authoring_review_json,OLD.authoring_review_json)
    OR NOT json_equal(NEW.local_research_json,OLD.local_research_json) BEGIN
    SELECT RAISE(ABORT,'published idea content is immutable');
END;

CREATE TRIGGER session_settings_advance_research_generation AFTER UPDATE ON session_settings
WHEN NEW.is_primary IS NOT OLD.is_primary OR (NEW.settings_json->'followups') IS NOT (OLD.settings_json->'followups') BEGIN
    UPDATE session_settings SET research_generation=OLD.research_generation+1 WHERE session_id=NEW.session_id;
END;

CREATE TRIGGER app_publications_notify_page_removal
AFTER DELETE ON app_publications
WHEN EXISTS (SELECT 1 FROM apps
             WHERE app_id=OLD.app_id AND publication_id=OLD.publication_id)
BEGIN
    INSERT INTO session_inventory_events(session_id,kind,operation)
    VALUES(OLD.app_id,'app','page_changed');
END;

CREATE TRIGGER session_resources_notify_page_removal
AFTER DELETE ON session_resources
WHEN ((OLD.kind='static_app_page_current' AND OLD.resource_id='current'
       AND EXISTS (SELECT 1 FROM session_resources WHERE session_id=OLD.session_id
                   AND kind='static_app_page_version' AND resource_id=OLD.data_json->>'version'))
   OR (OLD.kind='static_app_page_version'
       AND EXISTS (SELECT 1 FROM session_resources WHERE session_id=OLD.session_id
                   AND kind='static_app_page_current' AND resource_id='current' AND data_json->>'version'=OLD.resource_id)))
  AND NOT EXISTS (SELECT 1 FROM apps d JOIN app_publications pub
                  ON pub.app_id=d.app_id AND pub.publication_id=d.publication_id WHERE d.app_id=OLD.session_id)
BEGIN
    INSERT INTO session_inventory_events(session_id,kind,operation)
    VALUES(OLD.session_id,'app','page_changed');
END;

CREATE TRIGGER voice_incoming_calls_protect_final_status BEFORE UPDATE OF status ON voice_incoming_calls
WHEN OLD.status<>'ringing' OR NEW.status='ringing' BEGIN
 SELECT RAISE(ABORT,'invalid incoming transition');
END;

CREATE TRIGGER session_settings_validate_position_on_insert BEFORE INSERT ON session_settings
WHEN NEW.position IS NOT NULL AND (NEW.pinned_at IS NULL OR NEW.position<=0) BEGIN
    SELECT RAISE(ABORT,'pinned order requires a pinned session and a positive order');
END;

CREATE TRIGGER session_settings_validate_position_on_update AFTER UPDATE ON session_settings
WHEN NEW.pinned_at IS OLD.pinned_at AND NEW.position IS NOT NULL
    AND (NEW.pinned_at IS NULL OR NEW.position<=0) BEGIN
    SELECT RAISE(ABORT,'pinned order requires a pinned session and a positive order');
END;
