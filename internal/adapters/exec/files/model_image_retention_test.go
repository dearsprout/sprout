package files

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestPruneModelImages(t *testing.T) {
	s, _, private := testService(t)
	private = filepath.Join(private, "images")
	ctx := t.Context()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	img, _, err := media.PrepareModelImage(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	cutoff := now.Add(-30 * 24 * time.Hour)
	aged := func(name string, at time.Time) {
		if err := os.Chtimes(filepath.Join(private, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	save := func(session string) string {
		if _, err := s.SaveModelImage(ctx, session, img); err != nil {
			t.Fatal(err)
		}
		return imageKey(session, img.SHA256)
	}
	edge := save("edge")
	aged(edge, cutoff)
	untouched := []string{edge, save("new"), "model-read-a.json", "model-op-a.json", "process", "model-image-incomplete"}
	for _, name := range untouched[2:] {
		if err := os.WriteFile(filepath.Join(private, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		aged(name, cutoff.Add(-time.Hour))
	}
	n, err := s.PruneModelImages(ctx, now, func(context.Context, func(string, string)) error {
		t.Fatal("no expired candidates should access database")
		return nil
	})
	if err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, session := range []string{"orphan", "referenced", "resaved"} {
		aged(save(session), cutoff.Add(-time.Second))
	}
	stop := errors.New("interrupted scan")
	if n, err := s.PruneModelImages(ctx, now, func(context.Context, func(string, string)) error { return stop }); n != 0 || !errors.Is(err, stop) {
		t.Fatal(n, err)
	}
	n, err = s.PruneModelImages(ctx, now, func(_ context.Context, visit func(string, string)) error {
		visit("referenced", img.SHA256)
		save("resaved")
		return nil
	})
	if n != 1 || err != nil {
		t.Fatal(n, err)
	}
	for _, name := range append(untouched, imageKey("referenced", img.SHA256), imageKey("resaved", img.SHA256)) {
		if _, err := os.Stat(filepath.Join(private, name)); err != nil {
			t.Fatal(name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(private, imageKey("orphan", img.SHA256))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
