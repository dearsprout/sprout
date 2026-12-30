package contract

import (
	"context"
	"encoding/json"
	"time"
)

// StoredSnapshot is the latest persisted image for a session-owned browser run.
// Image bytes are kept outside chat messages and their replay events.
type StoredSnapshot struct {
	PNG        []byte
	CapturedAt time.Time
	SHA256     string
	Width      int
	Height     int
	TabsJSON   json.RawMessage
}

type SnapshotStore interface {
	SaveBrowserSnapshot(ctx context.Context, session, id string, image []byte, tabs json.RawMessage) error
	BrowserSnapshot(ctx context.Context, session, id string) (StoredSnapshot, error)
}

// ScreenshotMetadata exposes a browser store URL relative to the assistant
// home. Physical paths remain private to the host.
type ScreenshotMetadata struct {
	ActionID         string `json:"action_id,omitempty"`
	URL              string `json:"url"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	ContentType      string `json:"content_type"`
	UpdatedAtMS      int64  `json:"updated_at_ms"`
	SHA256           string `json:"sha256"`
	Bytes            int64  `json:"bytes"`
	ActionIndex      *int64 `json:"action_index,omitempty"`
	BrokerInstanceID string `json:"broker_instance_id,omitempty"`
	Sequence         int64  `json:"sequence"`
}

type SnapshotMetadataStore interface {
	SaveBrowserSnapshotMetadata(context.Context, string, string, ScreenshotMetadata, json.RawMessage) error
	BrowserSnapshotMetadata(context.Context, string, string) (ScreenshotMetadata, json.RawMessage, error)
	BrowserSnapshotReferences(context.Context) ([]string, error)
}

// SnapshotPrefix names a file relative to the instance browser store.
const SnapshotPrefix = "browser/"
