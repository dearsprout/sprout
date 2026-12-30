// Package video extracts still images from bounded, self-contained MP4 files.
package video

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
)

var (
	ErrUnavailable = errors.New("video frames unavailable")
	slots          = make(chan struct{}, 2)
)

const (
	maxDuration = 2 * time.Hour
	modelEdge   = 576
)

type output uint8

const (
	modelJPEG output = iota
	firstPNG
	exactPNG
)

// Frames returns one JPEG per requested second. A nil entry means the exact
// position could not be decoded. Never substitute a nearby keyframe.
func Frames(ctx context.Context, data []byte, seconds []float64) ([][]byte, error) {
	return extract(ctx, data, seconds, modelJPEG)
}

func Cover(ctx context.Context, data []byte) ([]byte, error) {
	return pngFrame(ctx, data, 0, firstPNG)
}

// ThumbnailAt never skips a black frame, even when the requested time is zero.
func ThumbnailAt(ctx context.Context, data []byte, seconds float64) ([]byte, error) {
	return pngFrame(ctx, data, seconds, exactPNG)
}

func pngFrame(ctx context.Context, data []byte, seconds float64, mode output) ([]byte, error) {
	frames, err := extract(ctx, data, []float64{seconds}, mode)
	if err != nil {
		return nil, err
	}
	if len(frames[0]) == 0 || media.ValidateThumbnail(frames[0]) != nil {
		return nil, ErrUnavailable
	}
	return frames[0], nil
}

func extract(ctx context.Context, data []byte, seconds []float64, mode output) ([][]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(seconds) == 0 || len(seconds) > media.MaxContextImages {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	info, err := media.InspectVideo(data)
	if err != nil {
		return nil, err
	}
	if !media.SelfContainedVideo(data) || info.DurationMS > maxDuration.Milliseconds() || info.Width > 8192 || info.Height > 8192 || int64(info.Width)*int64(info.Height) > 16_000_000 {
		return nil, ErrUnavailable
	}
	for _, s := range seconds {
		if !(s >= 0 && s <= maxDuration.Seconds()) || (info.DurationMS > 0 && s > float64(info.DurationMS)/1000) {
			return nil, media.ErrVideoTime
		}
	}
	raw, err := decode(ctx, data, seconds, mode)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(seconds))
	ok := false
	for i := range out {
		if len(raw) < 4 {
			return nil, ErrUnavailable
		}
		n := int(binary.BigEndian.Uint32(raw))
		raw = raw[4:]
		if n > media.MaxThumbnailBytes || n > len(raw) {
			return nil, ErrUnavailable
		}
		if n > 0 {
			out[i] = raw[:n:n]
			ok = true
		}
		raw = raw[n:]
	}
	if !ok || len(raw) != 0 {
		return nil, ErrUnavailable
	}
	return out, nil
}

func thumbnail(img image.Image) ([]byte, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	if out.Len() <= media.MaxThumbnailBytes {
		return out.Bytes(), nil
	}
	b := img.Bounds()
	edge := max(b.Dx(), b.Dy())
	dst := image.NewRGBA(image.Rect(0, 0, max(1, b.Dx()*384/edge), max(1, b.Dy()*384/edge)))
	draw.BiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	out.Reset()
	if err := png.Encode(&out, dst); err != nil || out.Len() > media.MaxThumbnailBytes {
		return nil, ErrUnavailable
	}
	return out.Bytes(), nil
}
