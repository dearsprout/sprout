package contract

import (
	"errors"

	"github.com/dearsprout/sprout/internal/shared/media"
)

const (
	ArtifactReady         = "ready"
	ArtifactDeleted       = "deleted"
	VideoMediaType        = "video/mp4"
	MaxWorkspaceTextBytes = 64 << 10
)

var ErrFileMissing = errors.New("artifact_file_missing")

type Artifact = media.Attachment

type ArtifactWrite struct {
	Key        string
	Signature  string
	Path       string
	MediaType  string
	Content    []byte
	Thumbnail  []byte
	Replace    string
	Exclusive  bool
	PresentNow bool
	File       bool // Immutable snapshot, even for text files.
}

type VideoImport struct {
	RequestID    string
	Name         string
	Caption      string
	AttachToChat bool
	Content      []byte
	Thumbnail    []byte
}

type VideoImportResult struct {
	Artifact  Artifact `json:"artifact"`
	MessageID string   `json:"messageId,omitempty"`
}

type StreamMetadata struct {
	Artifact
	ETag string
}

type ImageImport struct {
	RequestID    string
	Name         string
	Caption      string
	AttachToChat bool
	Content      []byte
}

type ImageImportResult struct {
	Artifact  Artifact `json:"artifact"`
	MessageID string   `json:"messageId,omitempty"`
}
