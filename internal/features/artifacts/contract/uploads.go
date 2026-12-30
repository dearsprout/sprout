package contract

import (
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

const MaxAttachmentsPerMessage = 10

const UploadLifetime = 24 * time.Hour

var (
	ErrUploadTooLarge = errors.New("upload exceeds the supported size")
	ErrUploadType     = errors.New("unsupported upload format")
)

type MissingUploads struct{ IDs []string }

func (*MissingUploads) Error() string { return "upload_not_found" }

type UploadInput struct {
	RequestID string
	Name      string
	Content   []byte
	Thumbnail []byte
}

type Upload struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Name         string    `json:"name"`
	MediaType    string    `json:"mediaType"`
	Size         int       `json:"size"`
	DurationMS   int64     `json:"durationMs,omitempty"`
	Width        int       `json:"width,omitempty"`
	Height       int       `json:"height,omitempty"`
	HasThumbnail bool      `json:"hasThumbnail"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

func ValidUploadID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "upl_")
	if !ok || len(suffix) != 32 {
		return false
	}
	var decoded [16]byte
	_, err := hex.Decode(decoded[:], []byte(suffix))
	return err == nil
}

func ValidUploadIDs(ids []string) bool {
	if len(ids) > MaxAttachmentsPerMessage {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !ValidUploadID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
