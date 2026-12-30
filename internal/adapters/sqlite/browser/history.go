package browser

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const activeRun = "(b.status IN ('starting','ready','waiting_for_user'))"
const historyQuery = `SELECT b.browser_run_id,b.session_id,p.title,p.kind,a.archived_at IS NOT NULL,
 b.title,b.runtime_kind,b.status,b.latest_screenshot_json IS NOT NULL,b.revision,b.created_at,b.updated_at,
 CAST(b.updated_at AS TEXT) FROM active_browser_runs b
 JOIN active_session_settings p ON p.session_id=b.session_id JOIN active_sessions a ON a.session_id=b.session_id
 WHERE ` + activeRun + `=?1 `
const historyBefore = "AND (b.updated_at,b.session_id,b.browser_run_id)<(?2,?3,?4) "
const historyOrder = "ORDER BY b.updated_at DESC,b.session_id DESC,b.browser_run_id DESC LIMIT ?"

type historyCursor struct {
	Active          bool
	At, Session, ID string
}

func (s *BrowserStore) BrowserHistory(ctx context.Context, cursor string, limit int) (browserdata.BrowserHistory, error) {
	out := browserdata.BrowserHistory{Runs: []browserdata.BrowserRecord{}}
	if limit < 1 || limit > 100 || len(cursor) > 4096 {
		return out, recorderr.ErrInvalid
	}
	cur := historyCursor{Active: true}
	if cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(b, &cur) != nil || cur.At == "" || cur.Session == "" || cur.ID == "" {
			return out, recorderr.ErrInvalid
		}
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out.Seq, err = transaction.PanelSeq(ctx, tx)
	if err != nil {
		return out, err
	}

	// Seek separately in the active and finished partitions so even a deep
	// page of history starts at the cursor. Run IDs are unique per session.
	var last historyCursor
	for {
		query := historyQuery
		args := []any{cur.Active}
		if cur.At != "" {
			query += historyBefore
			args = append(args, cur.At, cur.Session, cur.ID)
		}
		rows, err := tx.QueryContext(ctx, query+historyOrder, append(args, limit+1-len(out.Runs))...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			if len(out.Runs) == limit {
				raw, err := json.Marshal(last)
				if err != nil {
					rows.Close()
					return out, err
				}
				out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
				break
			}
			var r browserdata.BrowserRecord
			if err = rows.Scan(&r.ID, &r.SessionID, &r.SessionTitle, &r.SessionKind, &r.SessionArchived, &r.Title, &r.Runtime, &r.Status, &r.PreviewAvailable, &r.Revision, common.TimeInto(&r.CreatedAt), common.TimeInto(&r.UpdatedAt), &cur.At); err != nil {
				rows.Close()
				return out, err
			}
			r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC()
			out.Runs = append(out.Runs, r)
			cur.Session, cur.ID = r.SessionID, r.ID
			last = cur
		}
		if err = rows.Close(); err != nil {
			return out, err
		}
		if err = rows.Err(); err != nil {
			return out, err
		}
		if !cur.Active || out.NextCursor != "" {
			break
		}
		cur = historyCursor{}
	}
	return out, tx.Commit()
}
