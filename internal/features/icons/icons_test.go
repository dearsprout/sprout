package icons

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"io"
	"strings"
	"testing"
)

func TestCatalogMatchesEmbeddedPNGs(t *testing.T) {
	z, err := zip.NewReader(strings.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != len(byName) || len(byName) != 1110 {
		t.Fatalf("files=%d catalog=%d", len(z.File), len(byName))
	}
	for i, file := range z.File {
		name, ok := strings.CutSuffix(file.Name, ".png")
		if !ok || !Valid(name) || file.Method != zip.Store || file.Mode() != 0644 ||
			file.Modified.UTC().Format("2006-01-02T15:04:05") != "1980-01-01T00:00:00" ||
			i > 0 && z.File[i-1].Name >= file.Name {
			t.Fatal("invalid icon entry", file.Name)
		}
		data, err := PNG(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if len(data) >= 512<<10 {
			t.Fatalf("%s exceeds PNG size limit: %d bytes", name, len(data))
		}
		if ETag(name) != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatal("digest mismatch", name)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds() != image.Rect(0, 0, 256, 256) {
			t.Fatal("invalid PNG", name, err)
		}
		paletted, ok := img.(*image.Paletted)
		if !ok || paletted.Opaque() {
			t.Fatal("expected indexed PNG with transparency", name)
		}
		if _, _, _, a := paletted.At(0, 0).RGBA(); a != 0 {
			t.Fatal("expected transparent background", name)
		}
	}
}

func TestConcurrentReads(t *testing.T) {
	for i := range 16 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			for _, name := range []string{"pool_8_ball", "male_sign", "open_book", "parachute"} {
				data, err := PNG(name)
				if err != nil || ETag(name) != fmt.Sprintf("%x", sha256.Sum256(data)) {
					t.Fatalf("%s: %v", name, err)
				}
				data[0] = 0
				again, err := PNG(name)
				if err != nil || again[0] != 0x89 {
					t.Fatal("caller mutated embedded PNG", name)
				}
			}
		})
	}
}

func TestInvalidArchives(t *testing.T) {
	names := []string{"bell"}
	bundle := func(names ...string) string {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, name := range names {
			f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(f, "test content"); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	good := bundle("bell.png")
	if _, err := indexIcons(good, names); err != nil {
		t.Fatal(err)
	}
	for label, raw := range map[string]string{
		"truncated": good[:len(good)-10],
		"CRC":       strings.Replace(good, "test content", "lost content", 1),
		"missing":   bundle("other.png"),
		"extra":     bundle("bell.png", "other.png"),
		"duplicate": bundle("bell.png", "bell.png"),
	} {
		if _, err := indexIcons(raw, names); err == nil {
			t.Errorf("accepted %s archive", label)
		}
	}
}
