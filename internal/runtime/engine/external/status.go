package external

import (
	"context"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// ImageDriver runs one private generation without access to host tools.
type ImageDriver interface {
	GenerateImage(context.Context, ImageRequest) ([]byte, error)
}

type ImageRequest struct {
	Prompt     string
	References []llm.Image
	MaxBytes   int
}

const (
	ImageUnsupported     Failure = "image_unsupported"
	ImageProbeFailed     Failure = "image_probe_failed"
	ImageMissing         Failure = "image_missing"
	ImageInvalid         Failure = "image_invalid"
	ImageFileUnavailable Failure = "image_file_unavailable"
)

// ManagedDriver also exposes read-only discovery and scoped history cleanup to the host.
type ManagedDriver interface {
	Driver
	Inspect(context.Context, bool) (Status, error)
	Delete(context.Context, string, string) error
}

type Model struct {
	ID, Name            string
	ImageInput, Default bool
	Efforts             []string // nil when not queried, empty when no options are offered
}
type Window struct {
	UsedPercent, WindowDurationMins int
	ResetsAt                        int64
}
type RateLimits struct{ Primary, Secondary *Window }
type Status struct {
	Path, Version    string
	LoggedIn         bool
	ImageGeneration  bool
	ImageProbeFailed bool
	Models           []Model
	Limits           *RateLimits
}
