package video

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
)

func clip(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../shared/media/testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeMP4(t *testing.T) {
	data := clip(t)
	if !Available {
		if _, err := Cover(t.Context(), data); !errors.Is(err, ErrUnavailable) {
			t.Fatal(err)
		}
		return
	}
	for _, tc := range []struct {
		name  string
		times []float64
	}{
		{"exact", []float64{0, .05, .1, .3, .4}},
		{"unknown", []float64{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := bytes.Clone(data)
			if tc.name == "unknown" {
				clear(b[bytes.Index(b, []byte("mvhd"))+20:][:4])
			}
			frames, err := Frames(t.Context(), b, tc.times)
			if err != nil {
				t.Fatal(err)
			}
			for i, d := range frames {
				cfg, format, err := image.DecodeConfig(bytes.NewReader(d))
				if err != nil || format != "jpeg" || cfg.Width != 16 || cfg.Height != 16 {
					t.Fatalf("at %v: %v %v", tc.times[i], cfg, err)
				}
			}
		})
	}
	cover, err := Cover(t.Context(), data)
	if err != nil || len(cover) == 0 || media.ValidateThumbnail(cover) != nil {
		t.Fatalf("cover %d %v", len(cover), err)
	}
}

func TestFrameBounds(t *testing.T) {
	b := clip(t)
	for _, s := range []float64{-1, .401, math.Inf(1), math.NaN()} {
		if _, err := Frames(t.Context(), b, []float64{s}); err == nil {
			t.Errorf("accepted %v", s)
		}
	}
	if _, err := Cover(t.Context(), b[:len(b)-1]); err == nil {
		t.Fatal("truncated file")
	}
	external := bytes.Clone(b)
	external[bytes.Index(external, []byte("url "))+7] = 0
	if media.ValidateVideo(external) != nil || media.SelfContainedVideo(external) {
		t.Fatal("data reference not rejected")
	}
	if _, err := Cover(t.Context(), external); err == nil {
		t.Fatal("external reference")
	}
	binary.BigEndian.PutUint32(b[bytes.Index(b, []byte("mvhd"))+20:], math.MaxUint32-1)
	if _, err := Cover(t.Context(), b); err == nil {
		t.Fatal("overlong video")
	}
}

func TestFrameCancellation(t *testing.T) {
	data := clip(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Cover(ctx, data); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if Available {
		deadline, stop := context.WithTimeout(t.Context(), time.Millisecond)
		defer stop()
		if _, err := Frames(deadline, data, []float64{0, .1, .2, .3}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("native deadline: %v", err)
		}
	}
	for range cap(slots) {
		slots <- struct{}{}
		defer func() { <-slots }()
	}
	ctx, cancel = context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := Cover(ctx, data); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
}

func TestNoisyThumbnail(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 720, 720))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < len(img.Pix); i += 4 {
		binary.LittleEndian.PutUint32(img.Pix[i:], rng.Uint32()|0xff000000)
	}
	b, err := thumbnail(img)
	cfg, e := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || e != nil || cfg.Width != 384 || len(b) > 1<<20 {
		t.Fatal(cfg, len(b), e, err)
	}
}

func TestPreferredRotation(t *testing.T) {
	if !Available {
		t.Skip("native decoder unavailable")
	}
	b, err := os.ReadFile("../../../features/identity/defaults/sprout.mp4")
	if err != nil {
		t.Fatal(err)
	}
	read := func() image.Image {
		cover, err := Cover(t.Context(), b)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(cover))
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	orig := read()
	matrix := b[bytes.Index(b, []byte("tkhd"))+44:]
	for i, v := range []int32{0, 65536, 0, -65536, 0, 0, int32(binary.BigEndian.Uint32(matrix[40:])), 0, 1 << 30} {
		binary.BigEndian.PutUint32(matrix[i*4:], uint32(v))
	}
	rotated := read()
	w, h := orig.Bounds().Dx(), orig.Bounds().Dy()
	if rotated.Bounds().Dx() != h || rotated.Bounds().Dy() != w {
		t.Fatalf("rotation %v to %v", orig.Bounds(), rotated.Bounds())
	}
	var mismatch, changed int
	for y := 0; y < h; y += 5 {
		for x := 0; x < w; x += 5 {
			r, _, _, _ := orig.At(x, y).RGBA()
			d, _, _, _ := rotated.At(h-1-y, x).RGBA()
			if math.Abs(float64(r)-float64(d)) > 10*257 {
				mismatch++
			}
			if orig.At(x, y) != orig.At(w-1-x, h-1-y) {
				changed++
			}
		}
	}
	if changed == 0 || mismatch > w*h/500 {
		t.Fatal("rotation", mismatch, changed)
	}
}
