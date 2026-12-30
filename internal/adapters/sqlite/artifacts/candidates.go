package artifacts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (s *ArtifactsStore) AvatarReceipt(ctx context.Context, w workdata.Work, key, signature string) (string, error) {
	var previous, reply string
	err := s.Pool.QueryRowContext(ctx, `SELECT payload_json->>'signature',payload_json->>'reply' FROM work_records r JOIN active_work_items w USING(work_id)
 WHERE work_id=? AND session_id=? AND domain=?`, w.ID, w.SessionID, "avatar/"+key).Scan(&previous, &reply)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err == nil && previous != signature {
		return "", record.ErrConflict
	}
	return reply, err
}

// The ordered attachment writes, private candidate metadata and public
// recovery result become visible together, even if the runner dies next.
func (s *ArtifactsStore) SaveAvatarCandidates(ctx context.Context, w workdata.Work, key, signature, request, reply string, items []data.Candidate) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		now := common.TimeBind(time.Now().UTC())
		for i, c := range items {
			var item artifactsdata.Artifact
			in := artifactsdata.ArtifactWrite{Key: fmt.Sprintf("%s/%d", key, i), Signature: signature, Path: "avatar/" + c.ID + ".png", MediaType: "image/png", Content: c.Data, Thumbnail: c.Thumbnail, Exclusive: true}
			if err := writeArtifact(ctx, tx, w, in, media.VideoInfo{}, &item); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO avatar_candidates(candidate_id,session_id,effect_id,position,user_request,species,has_limbs,prompt,title,summary,inspection_status,artifact_id,created_at)
   VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, w.SessionID, key, i+1, request, c.Species, c.HasLimbs, c.Prompt, c.Title, c.Summary, c.Inspection, item.ID, now); err != nil {
				return err
			}
		}
		return transaction.StoreDomain(ctx, tx, w.ID, "avatar/"+key, map[string]string{"signature": signature, "reply": reply})
	})
}

const liveCandidates = ` FROM active_avatar_candidates c JOIN active_artifacts a USING(session_id,artifact_id)
 WHERE a.deleted_at IS NULL AND a.content_sha256 IS NOT NULL `

func (s *ArtifactsStore) AvatarCandidate(ctx context.Context, id string) (data.Candidate, error) {
	var c data.Candidate
	var digest []byte
	var size int
	err := s.Pool.QueryRowContext(ctx, `SELECT candidate_id,species,has_limbs,unhex(a.content_sha256),a.content_bytes,(SELECT assets_json FROM avatar_motion_plans m WHERE m.candidate_id=c.candidate_id)`+liveCandidates+` AND candidate_id=?`, id).Scan(&c.ID, &c.Species, &c.HasLimbs, &digest, &size, common.JsonInto(&c.Assets))
	if err != nil {
		return c, transaction.Missing(err)
	}
	c.Data, err = s.ReadFile("image/png", digest, size)
	return c, err
}

// Range requests need the published paths only, never the candidate image blob.
func (s *ArtifactsStore) CandidateAvatarAssets(ctx context.Context, id string) (data.CandidateAssets, error) {
	var assets data.CandidateAssets
	err := s.Pool.QueryRowContext(ctx, `SELECT (SELECT assets_json FROM avatar_motion_plans m WHERE m.candidate_id=c.candidate_id)`+liveCandidates+` AND candidate_id=?`, id).Scan(common.JsonInto(&assets))
	return assets, transaction.Missing(err)
}

func (s *ArtifactsStore) RecentAvatarCandidates(ctx context.Context) ([]data.Candidate, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT candidate_id,title,summary,created_at`+liveCandidates+` ORDER BY created_at DESC, position LIMIT 12`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Candidate, error) {
		var c data.Candidate
		err := row.Scan(&c.ID, &c.Title, &c.Summary, common.TimeInto(&c.CreatedAt))
		return c, err
	})
}

func (s *ArtifactsStore) PreviousAvatarOptions(ctx context.Context, session string) ([]data.Candidate, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT position,title,summary,prompt,a.thumbnail`+liveCandidates+`
 AND c.session_id=?1 AND effect_id=(SELECT effect_id FROM active_avatar_candidates WHERE session_id=?1 ORDER BY candidate_seq DESC LIMIT 1) ORDER BY position`, session)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Candidate, error) {
		var c data.Candidate
		err := row.Scan(&c.Position, &c.Title, &c.Summary, &c.Prompt, &c.Thumbnail)
		return c, err
	})
}
