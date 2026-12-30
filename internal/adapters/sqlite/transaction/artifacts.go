package transaction

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"path"
	"time"
)

const ArtifactColumns = `a.artifact_id,a.path,a.media_type,a.content_bytes,a.modified_at,a.deleted_at,
	(a.thumbnail IS NOT NULL),a.duration_ms,a.width,a.height`

const ArtifactReturningColumns = `artifact_id,path,media_type,content_bytes,modified_at,deleted_at,(thumbnail IS NOT NULL),
	duration_ms,width,height`

const MessageAttachmentsProjection = `(SELECT json_group_array(json(json_patch('{}',json_object(
 'id',a.artifact_id,'path',a.path,'name',a.path,
 'mediaType',a.media_type,'size',a.content_bytes,
 'choice',CASE WHEN a.deleted_at IS NULL THEN (SELECT json_object('number',c.position,'title',c.title)
    FROM active_avatar_candidates c WHERE c.session_id=a.session_id AND c.artifact_id=a.artifact_id) END,
 'durationMs',NULLIF(a.duration_ms,0),'width',NULLIF(a.width,0),'height',NULLIF(a.height,0),
 'modifiedAt',replace(replace(a.modified_at,' ','T'),'+00:00','Z'),
 'hasThumbnail',json(CASE WHEN a.thumbnail IS NOT NULL THEN 'true' ELSE 'false' END),
 'status',CASE WHEN a.deleted_at IS NULL THEN 'ready' ELSE 'deleted' END
 ))) ORDER BY ma.position) FROM active_message_artifacts ma JOIN active_artifacts a USING(session_id,artifact_id)
 WHERE ma.session_id=?1 AND ma.event_seq=m.event_seq)`

func ScanArtifact(row common.Scanner, extra ...any) (artifactsdata.Artifact, error) {
	var item artifactsdata.Artifact
	var modified, deleted *time.Time
	err := row.Scan(append([]any{&item.ID, &item.Path, &item.MediaType, &item.Size, common.NullableTimeInto(&modified), common.NullableTimeInto(&deleted), &item.HasThumbnail,
		&item.DurationMS, &item.Width, &item.Height}, extra...)...)
	if err != nil {
		return item, Missing(err)
	}
	item.Name = path.Base(item.Path)
	item.Status = artifactsdata.ArtifactReady
	if deleted != nil {
		item.Status = artifactsdata.ArtifactDeleted
	}
	if modified != nil {
		item.ModifiedAt = modified.UTC()
	}
	return item, nil
}

type RowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func WriteWorkspaceText(ctx context.Context, tx *common.Tx, sessionID, filename, body string, at time.Time) error {
	raw, err := json.Marshal(struct {
		Path       string    `json:"path"`
		Body       string    `json:"body"`
		ModifiedAt time.Time `json:"modified_at"`
	}{filename, body, at})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json)
		VALUES(?1,'file',?2,?3)
		ON CONFLICT(session_id,kind,resource_id) DO UPDATE SET data_json=excluded.data_json`, sessionID, filename, string(raw))
	return err
}

func PublishArtifact(ctx context.Context, tx *common.Tx, sessionID, workID, id, op string) error {
	data, err := json.Marshal(struct {
		ArtifactID string `json:"artifactId"`
		Operation  string `json:"operation"`
	}{id, op})
	if err != nil {
		return err
	}
	return AppendEvent(ctx, tx, sessionID, workID, "artifact.updated", "", "", data)
}

func ArtifactMessageID(workID, id string) string {
	sum := sha256.Sum256([]byte("sprout:artifact:" + workID + ":" + id))
	return hex.EncodeToString(sum[:16])
}

func AppendArtifactMessage(ctx context.Context, tx *common.Tx, work workdata.Work, item artifactsdata.Artifact) error {
	origin := work.ID
	if work.DelegationContinuation {
		// A later continuation may collect the same child again.
		origin = work.ParentID
	}
	id := ArtifactMessageID(origin, item.ID)
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM active_messages WHERE message_id=?)", id).Scan(&exists); err != nil || exists {
		return err
	}
	_, err := appendMessageWithData(ctx, tx, work.SessionID, work.ID, chatdata.Message{
		ID: id, Role: "assistant", Attachments: []artifactsdata.Artifact{item},
	})
	return err
}

// Only mutable workspace writes and candidate sets are delivered at finish.
// Immutable snapshots are either presented in their write transaction or private.
func attachmentsForWork(ctx context.Context, tx *common.Tx, work workdata.Work) ([]artifactsdata.Artifact, error) {
	if work.DelegationContinuation {
		files, err := DelegatedArtifacts(ctx, tx, work)
		if err != nil {
			return nil, err
		}
		var attachments []artifactsdata.Artifact
		for _, item := range files {
			attachments = append(attachments, item.Artifact)
		}
		return attachments, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+ArtifactColumns+`,(SELECT json_object('number',c.position,'title',c.title) FROM active_avatar_candidates c WHERE c.session_id=a.session_id AND c.artifact_id=a.artifact_id)
		FROM (SELECT artifact_id,min(write_seq) AS first_write FROM artifact_writes
		      WHERE session_id=?1 AND work_id=?2 GROUP BY artifact_id) w
		JOIN active_artifacts a ON a.session_id=?1 AND a.artifact_id=w.artifact_id
		WHERE NOT ?3 OR (a.deleted_at IS NULL AND (a.content_sha256 IS NULL OR EXISTS (
			SELECT 1 FROM active_avatar_candidates c WHERE c.session_id=a.session_id AND c.artifact_id=a.artifact_id)))
		ORDER BY w.first_write`, work.SessionID, work.ID, work.InteractiveChat())
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (artifactsdata.Artifact, error) {
		var extra *media.Choice
		item, err := ScanArtifact(row, common.JsonInto(&extra))
		item.Choice = extra
		return item, err
	})
}

type DelegatedAttachment struct {
	WorkID string
	artifactsdata.Artifact
}

// Use committed child writes only, never IDs supplied in a report.
func DelegatedArtifacts(ctx context.Context, db common.Queryer, work workdata.Work) ([]DelegatedAttachment, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+ArtifactColumns+`,w.work_id
 FROM active_work_items w
 JOIN artifact_writes aw ON aw.session_id=w.session_id AND aw.work_id=w.work_id
 JOIN active_artifacts a ON a.session_id=aw.session_id AND a.artifact_id=aw.artifact_id
 WHERE `+DelegatedResultFilter+` AND w.status='completed'
 AND w.metadata_json->>'delegationRole' IS NULL AND NOT coalesce(w.metadata_json->>'backgroundSilent',0)
 AND a.deleted_at IS NULL AND NOT EXISTS(SELECT 1 FROM active_avatar_candidates c WHERE c.session_id=a.session_id AND c.artifact_id=a.artifact_id)
 GROUP BY a.artifact_id
 ORDER BY min(aw.write_seq)`, work.SessionID, work.ParentID, work.ID)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (DelegatedAttachment, error) {
		var item DelegatedAttachment
		var err error
		item.Artifact, err = ScanArtifact(row, &item.WorkID)
		return item, err
	})
}

func LastArtifactMessage(ctx context.Context, db RowQueryer, session, work string) (string, string, error) {
	var id, body string
	err := db.QueryRowContext(ctx, `SELECT m.message_id,m.body FROM run_events r
		JOIN chat_events e USING(event_seq) JOIN active_messages m USING(event_seq)
		JOIN active_message_artifacts ma USING(event_seq)
		WHERE r.work_id=? AND ma.session_id=? AND m.role='assistant' AND e.visibility='visible'
		ORDER BY r.event_seq DESC LIMIT 1`, work, session).Scan(&id, &body)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return id, body, err
}
