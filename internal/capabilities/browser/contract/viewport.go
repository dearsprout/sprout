package contract

import "context"

// Viewport describes the entire window surface, including scrollbar gutters,
// in CSS pixels. Each engine owns the scale of its backing image.
type Viewport struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

const (
	DefaultViewportWidth  = 960
	DefaultViewportHeight = 640
)

func DefaultViewport() Viewport {
	return Viewport{Width: DefaultViewportWidth, Height: DefaultViewportHeight}
}

func (v Viewport) Clamped() Viewport {
	return Viewport{Width: min(1440, max(320, v.Width)), Height: min(1200, max(320, v.Height))}
}

func (v Viewport) Scale() int {
	if v.Width < 600 {
		return 2
	}
	return 1
}

type ViewportEngine interface {
	ResizeViewport(context.Context, Viewport) error
}

// PNGByteLimit covers an opaque RGB surface, scanline filters and PNG chunks.
func (v Viewport) PNGByteLimit() int {
	return v.Width*v.Height*v.Scale()*v.Scale()*3 + (64 << 10)
}

const StandardSnapshotBytes = 8 << 20

// SnapshotByteLimit uses the stored PNG dimensions. Only the largest 2x
// surfaces can need more than the regular limit, even for incompressible RGB.
func SnapshotByteLimit(width, height int) int {
	css := Viewport{Width: width / 2, Height: height / 2}
	if width%2 == 0 && height%2 == 0 && css == css.Clamped() && css.Scale() == 2 {
		return max(StandardSnapshotBytes, css.PNGByteLimit())
	}
	return StandardSnapshotBytes
}

// ValidByteSize checks the stored byte count before any file read or full decode.
func (m ScreenshotMetadata) ValidByteSize() bool {
	return m.Bytes > 0 && m.Bytes <= int64(SnapshotByteLimit(m.Width, m.Height))
}
