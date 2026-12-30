CREATE INDEX "message_deletions_by_event_seq" ON message_deletions (event_seq);

CREATE VIEW feed_visible_posts AS SELECT p.* FROM feed_posts p
		WHERE NOT EXISTS (SELECT 1 FROM feed_post_tombstones d WHERE d.post_id=p.post_id);

CREATE TRIGGER message_deletions_unbind_threads_on_withdrawal AFTER INSERT ON message_deletions BEGIN
 UPDATE external_threads SET is_bound=0 WHERE is_bound=1 AND (session_id=NEW.session_id OR session_id IN (
  SELECT session_id FROM session_settings WHERE parent_session_id=NEW.session_id AND parent_event_seq>=NEW.event_seq));
END;

CREATE TRIGGER sessions_reject_retired BEFORE INSERT ON sessions
WHEN EXISTS(SELECT 1 FROM retired_sessions WHERE session_id=NEW.session_id) BEGIN
    SELECT RAISE(ABORT,'session ID has been retired');
END;

CREATE TRIGGER goals_skip_deleted BEFORE INSERT ON goals
WHEN EXISTS(SELECT 1 FROM goal_deletions removed WHERE removed.session_id=NEW.session_id
    AND removed.goal_id=NEW.goal_id) BEGIN
    SELECT RAISE(IGNORE);
END;
