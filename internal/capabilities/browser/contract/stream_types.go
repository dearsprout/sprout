package contract

import (
	"context"
)

// LiveFrame is one complete frame produced by the same engine that owns the
// window. Anchor is engine-private and never sent to a viewer.
type LiveFrame struct {
	TabID         string
	JPEG          []byte
	Width, Height int // CSS pixels
	PixelRatio    int `json:"-"` // JPEG pixels per CSS pixel
	Anchor        string
	// LiveOnly frames cannot become persistent previews after a site change.
	LiveOnly bool `json:"-"`
}

// LiveFrameSource holds one screencast until ctx is cancelled or Chrome exits.
// The callback must return promptly and the frame bytes must remain immutable.
type LiveFrameSource interface {
	StreamFrames(ctx context.Context, publish func(LiveFrame)) error
}

// LiveInputEngine accepts human input on an already validated live stream.
// Errors after possible external dispatch must include ErrOutcomeUnknown.
type LiveInputEngine interface {
	ApplyLiveInput(context.Context, LiveFrame, LiveInput) (LiveInputResult, error)
}

// LivePointerEngine releases only the pointer owned by this control connection.
type LivePointerEngine interface {
	ReleaseLivePointer(context.Context, string) error
}

type LiveInput struct {
	OwnerID, GestureID string
	Kind               string
	X, Y, ToX, ToY     int
	DeltaX, DeltaY     int
	Text, Key          string
	FocusedInput       bool
	FocusID            string
}

type LiveInputResult struct {
	Page          Page
	ClipboardText *string
	Focus         *LiveFocus
}

// LiveFocusEngine checks and describes editable fields for a human viewer.
type LiveFocusEngine interface {
	InspectLiveFocus(context.Context, LiveFrame, string) (LiveFocusView, error)
}

type PixelRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type LiveFocus struct {
	Bounds       *PixelRect `json:"bounds,omitempty"`
	ID           string     `json:"id"`
	InputMode    string     `json:"inputMode"`
	EnterKeyHint string     `json:"enterKeyHint,omitempty"`
}

type EditableRect struct {
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	InputMode string `json:"inputMode"`
}

type LiveFocusView struct {
	Focus     *LiveFocus
	Editables []EditableRect
	Active    bool
}

type StreamMode string

const (
	StreamObserve StreamMode = "observe"
	StreamControl StreamMode = "control"
)

type StreamFrame struct {
	LiveFrame
	ID       string
	Sequence uint64
	Revision int64
}
