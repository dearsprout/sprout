package contract

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/media"
)

var (
	ErrCovered     = errors.New("browser target is covered")
	ErrNotVisible  = errors.New("browser target is not visible")
	ErrDisabled    = errors.New("browser target is disabled")
	ErrNotEditable = errors.New("browser target is not editable")
	ErrMoving      = errors.New("browser target moved after observation")
	ErrAmbiguous   = errors.New("browser visual target is ambiguous")
	ErrUnsupported = errors.New("browser action is unsupported")
)

// Grounding is a single visual decision. Coordinates refer to the entire supplied
// image in normalized 0..1000 units. The host validates again before input.
type Grounding struct {
	Status string `json:"status"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Reason string `json:"reason"`
}
type Grounder func(context.Context, media.ModelImage, string) (Grounding, error)
type TargetEngine interface {
	ActTarget(context.Context, Action) (Page, error)
}
type ObservationImageEngine interface {
	ObservationImage(context.Context) (media.ModelImage, error)
}
