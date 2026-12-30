CREATE VIEW active_sessions AS SELECT * FROM sessions WHERE deleted_at IS NULL;
-- An event can outlive its source session through a visible fork prefix.
CREATE VIEW owned_messages AS SELECT m.* FROM messages m
 WHERE EXISTS(SELECT 1 FROM session_events se JOIN active_sessions s USING(session_id) WHERE se.event_seq=m.event_seq)
 OR EXISTS(SELECT 1 FROM session_events se JOIN session_settings fork ON fork.parent_session_id=se.session_id
 JOIN active_sessions s ON s.session_id=fork.session_id WHERE se.event_seq=m.event_seq AND fork.parent_event_seq>=se.event_seq);
CREATE VIEW active_messages AS SELECT * FROM owned_messages WHERE deleted_at IS NULL;
CREATE VIEW active_goals AS SELECT * FROM goals g WHERE deleted_at IS NULL
 AND EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=g.session_id);
CREATE VIEW active_feed_posts AS SELECT * FROM feed_posts WHERE deleted_at IS NULL;

-- History and SSE preserve stable anchors, even for withdrawn messages.
CREATE VIEW message_history AS SELECT message_id,event_seq,role,created_at,
 CASE WHEN deleted_at IS NULL THEN body END AS body, deleted_at FROM owned_messages;

CREATE INDEX active_sessions_by_update ON sessions(updated_at DESC,session_id) WHERE deleted_at IS NULL;
CREATE INDEX session_settings_by_prefix ON session_settings(parent_session_id,parent_event_seq) WHERE parent_session_id IS NOT NULL;
CREATE INDEX active_messages_by_event ON messages(event_seq DESC) WHERE deleted_at IS NULL;
CREATE INDEX session_events_by_event ON session_events(event_seq DESC,session_id);
CREATE INDEX active_goals_by_update ON goals(session_id,updated_at DESC,goal_id) WHERE deleted_at IS NULL;

CREATE TRIGGER sessions_notify_withdrawal AFTER UPDATE OF deleted_at ON sessions
WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL BEGIN
 INSERT INTO activity_events(payload_json) VALUES(json_object('kind','session.deleted','session_id',OLD.session_id));
END;

CREATE TRIGGER sessions_release_threads_on_withdrawal AFTER UPDATE OF deleted_at ON sessions
WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL BEGIN
 UPDATE external_threads SET session_id=NULL,run_id='',checkpoint_json=NULL,is_bound=0 WHERE session_id=OLD.session_id;
END;

CREATE TRIGGER messages_unbind_threads_on_withdrawal AFTER UPDATE OF deleted_at ON messages
WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL BEGIN
 UPDATE external_threads SET is_bound=0 WHERE is_bound=1 AND session_id IN (
  SELECT session_id FROM session_events WHERE event_seq=OLD.event_seq
  UNION ALL SELECT session_id FROM session_settings WHERE parent_event_seq>=OLD.event_seq
   AND parent_session_id IN (SELECT session_id FROM session_events WHERE event_seq=OLD.event_seq));
END;

CREATE TRIGGER sessions_reject_retired BEFORE INSERT ON sessions
WHEN EXISTS(SELECT 1 FROM sessions WHERE session_id=NEW.session_id AND deleted_at IS NOT NULL) BEGIN
 SELECT RAISE(ABORT,'session ID has been retired');
END;

CREATE TRIGGER goals_skip_deleted BEFORE INSERT ON goals
WHEN EXISTS(SELECT 1 FROM goals WHERE session_id=NEW.session_id AND goal_id=NEW.goal_id AND deleted_at IS NOT NULL) BEGIN
 SELECT RAISE(IGNORE);
END;

CREATE TRIGGER feed_preserve_withdrawal AFTER INSERT ON feed_posts
WHEN NEW.deleted_at IS NULL AND EXISTS(SELECT 1 FROM feed_continuation_receipts
 WHERE post_id=NEW.post_id AND deleted_at IS NOT NULL) BEGIN
 UPDATE feed_posts SET deleted_at=(SELECT deleted_at FROM feed_continuation_receipts WHERE post_id=NEW.post_id)
 WHERE post_id=NEW.post_id;
END;

CREATE VIEW active_session_settings AS SELECT t.* FROM session_settings t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_session_events AS SELECT t.* FROM session_events t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_session_resources AS SELECT t.* FROM session_resources t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_work_items AS SELECT t.rowid AS rowid,t.* FROM work_items t
 WHERE t.session_id IS NULL OR EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_activity_threads AS SELECT t.* FROM activity_threads t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_activity_events AS SELECT e.* FROM activity_events e
 WHERE e.session_id IS NULL OR EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=e.session_id);
CREATE VIEW active_approvals AS SELECT t.* FROM approvals t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_artifacts AS SELECT t.rowid AS rowid,t.* FROM artifacts t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_browser_runs AS SELECT t.* FROM browser_runs t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_browser_grants AS SELECT t.* FROM browser_grants t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_browser_task_grants AS SELECT t.* FROM browser_task_grants t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_watchers AS SELECT t.* FROM watchers t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_job_inputs AS SELECT t.* FROM job_inputs t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_message_parts AS SELECT t.* FROM message_parts t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id) AND EXISTS(SELECT 1 FROM active_messages m WHERE m.event_seq=t.event_seq);
CREATE VIEW active_message_artifacts AS SELECT t.* FROM message_artifacts t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id) AND EXISTS(SELECT 1 FROM active_messages m WHERE m.event_seq=t.event_seq);
CREATE VIEW active_message_reactions AS SELECT t.* FROM message_reactions t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id) AND EXISTS(SELECT 1 FROM active_messages m WHERE m.event_seq=t.event_seq);
CREATE VIEW active_quick_replies AS SELECT t.* FROM quick_replies t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id) AND EXISTS(SELECT 1 FROM active_messages m WHERE m.event_seq=t.event_seq);
CREATE VIEW active_widgets AS SELECT t.* FROM widgets t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_avatar_candidates AS SELECT t.* FROM avatar_candidates t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_voice_transcripts AS SELECT t.* FROM voice_transcripts t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_voice_incoming_calls AS SELECT t.* FROM voice_incoming_calls t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_idea_executions AS SELECT t.* FROM idea_executions t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_ideas AS SELECT t.* FROM ideas t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.owner_session_id);
CREATE VIEW active_apps AS SELECT t.* FROM apps t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_publications AS SELECT t.* FROM app_publications t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_images AS SELECT t.* FROM app_images t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_tasks AS SELECT t.* FROM app_tasks t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_schedules AS SELECT t.* FROM app_schedules t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_schedule_runs AS SELECT t.* FROM app_schedule_runs t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_followups AS SELECT t.* FROM app_followups t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_receipts AS SELECT t.* FROM app_receipts t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_actions AS SELECT t.* FROM app_actions t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_calls AS SELECT t.* FROM app_calls t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_app_public_search_rules AS SELECT t.* FROM app_public_search_rules t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.app_id);
CREATE VIEW active_alarm_commands AS SELECT t.rowid AS rowid,t.* FROM alarm_commands t
 WHERE EXISTS(SELECT 1 FROM active_sessions s WHERE s.session_id=t.session_id);
CREATE VIEW active_goal_entries AS SELECT t.* FROM goal_entries t
 WHERE EXISTS(SELECT 1 FROM active_goals g WHERE g.session_id=t.session_id AND g.goal_id=t.goal_id);
