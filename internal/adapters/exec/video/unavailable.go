//go:build !darwin || !cgo

package video

import "context"

// Hosts without the native decoder retain playback, supplied covers and text.
const Available = false

func decode(context.Context, []byte, []float64, output) ([]byte, error) { return nil, ErrUnavailable }
