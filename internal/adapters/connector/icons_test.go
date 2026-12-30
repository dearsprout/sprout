package connector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestBuiltinAppIcons(t *testing.T) {
	catalog, err := New()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err = catalog.WithBuiltins(serviceStore{}, t.TempDir(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range catalog.entries {
		id := entry.Definition.ID
		light, mime, err := catalog.Icon(id, false)
		if err != nil || mime != "image/png" || len(brandIconPaths[id]) != 0 {
			t.Fatalf("%s: unexpected icon or redundant SVG: %s, %v", id, mime, err)
		}
		img, err := png.Decode(bytes.NewReader(light))
		if err != nil || img.Bounds() != image.Rect(0, 0, 192, 192) || !img.(interface{ Opaque() bool }).Opaque() {
			t.Fatalf("%s: expected an opaque 192px app icon: %v", id, err)
		}
		dark, mime, err := catalog.Icon(id, true)
		if err != nil || mime != "image/png" || !bytes.Equal(light, dark) {
			t.Fatalf("%s: dark appearance did not return the same icon", id)
		}
	}
}

func TestPackageIconPrecedenceAndFallback(t *testing.T) {
	dir := t.TempDir()
	catalog, err := New(Registration{
		Definition: cc.Definition{ID: "mail", Name: "邮箱", ManagementKind: cc.Auth},
		Status:     func(context.Context) (Status, error) { return Status{}, nil },
		binding:    &packageBinding{pkg: Package{Directory: dir}},
	})
	if err != nil {
		t.Fatal(err)
	}
	builtin, err := appIcons.ReadFile("appicons/mail.png")
	if err != nil {
		t.Fatal(err)
	}
	check := func(light, dark []byte) {
		t.Helper()
		rows, err := catalog.List(t.Context())
		if err != nil || len(rows) != 1 {
			t.Fatalf("list: %v, %v", rows, err)
		}
		for _, tc := range []struct {
			dark       bool
			want       []byte
			url, query string
		}{
			{false, light, rows[0].Icon.URL, "?v="},
			{true, dark, rows[0].Icon.DarkURL, "?appearance=dark&v="},
		} {
			sum := sha256.Sum256(tc.want)
			wantURL := "/api/v1/connectors/mail/icon" + tc.query + fmt.Sprintf("%x", sum[:6])
			if tc.url != wantURL {
				t.Fatalf("got %s, want %s", tc.url, wantURL)
			}
			data, mime, err := catalog.Icon("mail", tc.dark)
			if err != nil || mime != "image/png" || !bytes.Equal(data, tc.want) {
				t.Fatalf("%s returned the wrong PNG: %v", tc.url, err)
			}
		}
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	makePNG := func(value byte) []byte {
		img := image.NewGray(image.Rect(0, 0, 96, 96))
		img.Pix[0] = value
		var buf bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.NoCompression}
		if err := encoder.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	light, dark, updated := makePNG(0), makePNG(1), makePNG(2)
	check(builtin, builtin)
	write("icon.png", light)
	check(light, light)
	write("icon-dark.png", dark)
	check(light, dark)

	// Replace in place without changing file size or mtime.
	path := filepath.Join(dir, "icon.png")
	info, err := os.Stat(path)
	if err != nil || info.Size() != int64(len(updated)) {
		t.Fatalf("expected same-size PNGs: %v", err)
	}
	write("icon.png", updated)
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	check(updated, dark)
	write("icon-dark.png", dark[:len(dark)-12]) // valid header, missing IEND
	check(updated, updated)
	write("icon.png", []byte("invalid"))
	check(builtin, builtin)
	write("icon-dark.png", dark)
	check(builtin, dark)
}
