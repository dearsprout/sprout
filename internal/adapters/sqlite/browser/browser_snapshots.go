package browser

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"io/fs"
	"math"
	"strings"
)

const (
	MaxBrowserSnapshotBytes     = browsercontract.StandardSnapshotBytes
	MaxBrowserSnapshotDimension = 16384
	maxBrowserSnapshotPixels    = 32 << 20
)

var _ browsercontract.SnapshotMetadataStore = (*BrowserStore)(nil)

func validBrowserSnapshotURL(raw string) bool {
	name, ok := strings.CutPrefix(raw, browsercontract.SnapshotPrefix)
	return ok && len(raw) <= 4096 && fs.ValidPath(name) && strings.HasSuffix(name, ".png") && !strings.ContainsAny(name, "\\:%?#\x00\r\n\t")
}

func validateBrowserSnapshotMetadata(meta browsercontract.ScreenshotMetadata, tabs json.RawMessage) error {
	digest, err := hex.DecodeString(meta.SHA256)
	var tab map[string]json.RawMessage
	tabErr := json.Unmarshal(tabs, &tab)
	if !validBrowserSnapshotURL(meta.URL) || meta.ContentType != "image/png" || meta.UpdatedAtMS <= 0 ||
		!meta.ValidByteSize() || err != nil || len(digest) != 32 ||
		meta.Width < 1 || meta.Height < 1 || meta.Width > MaxBrowserSnapshotDimension || meta.Height > MaxBrowserSnapshotDimension ||
		int64(meta.Width)*int64(meta.Height) > maxBrowserSnapshotPixels ||
		(meta.ActionIndex != nil && *meta.ActionIndex < 0) || tabErr != nil {
		return fmt.Errorf("%w: invalid browser screenshot metadata", recorderr.ErrInvalid)
	}
	return nil
}

func (s *BrowserStore) SaveBrowserSnapshotMetadata(ctx context.Context, session, id string, meta browsercontract.ScreenshotMetadata, tabs json.RawMessage) error {
	if strings.TrimSpace(session) == "" || strings.TrimSpace(id) == "" {
		return recorderr.ErrInvalid
	}
	if err := validateBrowserSnapshotMetadata(meta, tabs); err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		var previous string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(b.latest_screenshot_json,'')
			FROM active_browser_runs b JOIN active_sessions a USING(session_id)
			JOIN active_session_settings p USING(session_id)
			WHERE b.session_id=?1 AND b.browser_run_id=?2 AND a.archived_at IS NULL`, session, id).Scan(&previous); err != nil {
			return transaction.Missing(err)
		}
		var old browsercontract.ScreenshotMetadata
		if previous != "" {
			if err := json.Unmarshal([]byte(previous), &old); err != nil {
				return fmt.Errorf("decode browser screenshot metadata: %w", err)
			}
		}
		if old.Sequence < 0 || old.Sequence == math.MaxInt64 {
			return fmt.Errorf("%w: browser screenshot sequence exhausted", recorderr.ErrInvalid)
		}
		meta.Sequence = old.Sequence + 1
		data, err := json.Marshal(meta)
		if err != nil {
			return fmt.Errorf("%w: invalid browser screenshot metadata", recorderr.ErrInvalid)
		}
		_, err = tx.ExecContext(ctx, `UPDATE browser_runs SET latest_screenshot_json=?3,latest_tab_json=?4
			WHERE session_id=?1 AND browser_run_id=?2`, session, id, string(data), string(tabs))
		return err
	})
}

func (s *BrowserStore) BrowserSnapshotMetadata(ctx context.Context, session, id string) (browsercontract.ScreenshotMetadata, json.RawMessage, error) {
	if strings.TrimSpace(session) == "" || strings.TrimSpace(id) == "" {
		return browsercontract.ScreenshotMetadata{}, nil, recorderr.ErrInvalid
	}
	var data, tabs string
	err := s.Pool.QueryRowContext(ctx, `SELECT b.latest_screenshot_json,COALESCE(b.latest_tab_json,'null')
		FROM active_browser_runs b JOIN active_sessions a USING(session_id)
		JOIN active_session_settings p USING(session_id)
		WHERE b.session_id=?1 AND b.browser_run_id=?2 AND a.archived_at IS NULL AND b.latest_screenshot_json IS NOT NULL`, session, id).
		Scan(&data, &tabs)
	if err != nil {
		return browsercontract.ScreenshotMetadata{}, nil, transaction.Missing(err)
	}
	var meta browsercontract.ScreenshotMetadata
	if err := json.Unmarshal([]byte(data), &meta); err != nil {
		return browsercontract.ScreenshotMetadata{}, nil, err
	}
	return meta, json.RawMessage(tabs), nil
}

// BrowserSnapshotReferences includes archived runs so file cleanup never treats
// their retained history as unreferenced. It deliberately has no session filter.
func (s *BrowserStore) BrowserSnapshotReferences(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT DISTINCT json_extract(latest_screenshot_json,'$.url')
		FROM browser_runs WHERE latest_screenshot_json IS NOT NULL ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []string{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		if !validBrowserSnapshotURL(ref) {
			return nil, fmt.Errorf("%w: invalid stored browser screenshot reference", recorderr.ErrInvalid)
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}
