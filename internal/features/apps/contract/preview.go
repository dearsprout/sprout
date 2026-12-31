package contract

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	PreviewWidth       = 1440
	PreviewHeight      = 900
	PhoneWidth         = 390
	PhoneHeight        = 844
	PhoneCardHeight    = 260
	PhoneScale         = 2
	PreviewSourceLimit = 6 << 20
	PreviewCardLimit   = 2 << 20
)

var ErrPreviewUnavailable = errors.New("app preview renderer unavailable")
var ErrPreviewChanged = errors.New("app changed while rendering preview")

type PreviewQuery func(context.Context, string, json.RawMessage) (json.RawMessage, error)

// PreviewSource is an immutable publication/state snapshot. Query can only read
// that snapshot; it must never invoke actions, tasks, or external services.
type PreviewSource struct {
	Accent  string
	Dynamic bool
	Version string
	HTML    string
	Query   PreviewQuery
}

type PreviewVariant struct {
	Theme  string
	Layout string
}

func (v PreviewVariant) Valid() bool {
	return (v.Theme == "light" || v.Theme == "dark") && (v.Layout == "desktop" || v.Layout == "phone")
}

func (v PreviewVariant) ResourceID() string {
	if v.Layout == "phone" {
		return "phone-" + v.Theme
	}
	return v.Theme
}

type PreviewImage struct {
	Key string `json:"key"`
	PNG []byte `json:"png"`
}

type PreviewStore interface {
	AppPreviewVersion(context.Context, string) (string, error)
	AppPreviewSource(context.Context, string) (PreviewSource, error)
	LoadAppPreview(context.Context, string, PreviewVariant) (PreviewImage, error)
	SaveAppPreview(ctx context.Context, id string, variant PreviewVariant, version string, card PreviewImage, original []byte) error
	NotifyAppPreview(ctx context.Context, id, version string) error
}

type PreviewRenderer interface {
	RenderAppPreview(context.Context, PreviewSource, PreviewVariant) ([]byte, error)
}

var previewStyle = sha256.Sum256([]byte("app-preview-v7\x00" + AppTheme + "\x00" + AppCSS))

// PreviewKey covers both the publication address and the rendering inputs.
func PreviewKey(version, accent string, variant PreviewVariant) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(string(previewStyle[:])+"\x00"+accent+"\x00"+variant.Layout+"\x00"+variant.Theme+"\x00"+version)))
}
