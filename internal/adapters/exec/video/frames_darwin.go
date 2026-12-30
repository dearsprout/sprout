//go:build darwin && cgo

package video

/*
#cgo LDFLAGS: -framework Foundation -framework AVFoundation -framework CoreGraphics -framework CoreMedia
#include <stdlib.h>
void *video_open(const char *path, int edge, double limit, double *duration);
void video_close(void *generator);
int video_frame(void *generator, double at, double duration, unsigned char *pixels, int edge, int *width, int *height);
int video_over_limit(void);
*/
import "C"

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"time"
	"unsafe"

	"github.com/dearsprout/sprout/internal/shared/media"
)

const Available = true
const invalidTimeExit = 42
const workerArg = "--internal-mp4-frames"

type request struct {
	Path    string
	Seconds []float64
	Mode    output
}

// Run AVFoundation in a short-lived copy of the same executable. Even a
// synchronous codec hang or crash cannot hold a server goroutine or leak a slot.
func decode(ctx context.Context, data []byte, seconds []float64, mode output) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "sprout-*.mp4")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	body, err := json.Marshal(request{f.Name(), seconds, mode})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, workerArg)
	cmd.Env = []string{"GOMAXPROCS=2"}
	cmd.Stdin = bytes.NewReader(body)
	out := new(frameBuffer)
	cmd.Stdout = out
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == invalidTimeExit {
			return nil, media.ErrVideoTime
		}
		return nil, ErrUnavailable
	}
	return out.buf.Bytes(), nil
}

type frameBuffer struct{ buf bytes.Buffer }

func (b *frameBuffer) Write(p []byte) (int, error) {
	if len(p) > media.MaxContextImages*(4+media.MaxThumbnailBytes)-b.buf.Len() {
		return 0, ErrUnavailable
	}
	return b.buf.Write(p)
}

func init() {
	if len(os.Args) != 2 || os.Args[1] != workerArg {
		return
	}
	var req request
	if json.NewDecoder(io.LimitReader(os.Stdin, 8192)).Decode(&req) != nil || len(req.Seconds) == 0 || len(req.Seconds) > media.MaxContextImages {
		os.Exit(1)
	}
	// Bound native allocations as well as the fixed Go image buffers.
	go func() {
		for range time.Tick(50 * time.Millisecond) {
			if C.video_over_limit() != 0 {
				os.Exit(1)
			}
		}
	}()
	if !render(req) {
		os.Exit(1)
	}
	os.Exit(0)
}

func render(req request) bool {
	edge := modelEdge
	if req.Mode != modelJPEG {
		edge = media.MaxThumbnailEdge
	}
	path := C.CString(req.Path)
	defer C.free(unsafe.Pointer(path))
	var duration C.double
	gen := C.video_open(path, C.int(edge), C.double(maxDuration.Seconds()), &duration)
	if gen == nil {
		return false
	}
	defer C.video_close(gen)
	if req.Mode == exactPNG && duration > 0 && req.Seconds[0] > float64(duration) {
		os.Exit(invalidTimeExit)
	}
	pixels := make([]byte, edge*edge*4)
	frame := func(s float64) *image.RGBA {
		var w, h C.int
		if C.video_frame(gen, C.double(s), duration, (*C.uchar)(&pixels[0]), C.int(edge), &w, &h) == 0 {
			return nil
		}
		return &image.RGBA{Pix: pixels[:int(w*h*4)], Stride: int(w) * 4, Rect: image.Rect(0, 0, int(w), int(h))}
	}
	for _, s := range req.Seconds {
		var data []byte
		if img := frame(s); img != nil {
			if req.Mode != modelJPEG {
				data, _ = thumbnail(img)
				if req.Mode == firstPNG && dark(img) && duration > 0.1 {
					if next := frame(min(0.5, float64(duration)/3)); next != nil && !dark(next) {
						data, _ = thumbnail(next)
					}
				}
			} else {
				var buf bytes.Buffer
				if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}) == nil {
					data = buf.Bytes()
				}
			}
		}
		if binary.Write(os.Stdout, binary.BigEndian, uint32(len(data))) != nil {
			return false
		}
		if _, err := os.Stdout.Write(data); err != nil {
			return false
		}
	}
	return true
}

func dark(img *image.RGBA) bool {
	bright := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if max(img.Pix[i], img.Pix[i+1], img.Pix[i+2]) > 24 {
			bright++
		}
	}
	return bright*100 < len(img.Pix)/4
}
