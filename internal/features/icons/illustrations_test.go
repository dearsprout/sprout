package icons

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"image"
	"strings"
	"testing"

	"golang.org/x/image/webp"
)

func TestIllustrationCatalogue(t *testing.T) {
	z, err := zip.NewReader(strings.NewReader(illustrations), int64(len(illustrations)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != len(byName) || len(byURI) != len(byName) {
		t.Fatalf("WebP=%d unique=%d PNG=%d", len(z.File), len(byURI), len(byName))
	}
	for i, file := range z.File {
		name, ok := strings.CutSuffix(file.Name, ".webp")
		if !ok || !Valid(name) || file.Method != zip.Store || file.Mode() != 0644 ||
			file.Modified.UTC().Format("2006-01-02T15:04:05") != "1980-01-01T00:00:00" ||
			i > 0 && z.File[i-1].Name >= file.Name {
			t.Fatal("invalid illustration entry", file.Name)
		}
		data, err := readFile(file)
		if err != nil {
			t.Fatal(name, err)
		}
		img, err := webp.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds() != image.Rect(0, 0, 192, 192) {
			t.Fatal("invalid WebP", name, err)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatal("expected transparent background", name)
		}
		ref := `"sprout-icon:` + name + `"`
		expanded, err := ExpandIllustrations(ref, 256<<10)
		if err != nil || expanded != `"data:image/webp;base64,`+base64.StdEncoding.EncodeToString(data)+`"` || ShortenIllustrations(expanded) != ref {
			t.Fatal("incorrect illustration mapping", name, err)
		}
	}
}

func TestIllustrationLiteralsAndLimit(t *testing.T) {
	const other = `sprout-icon:purse "prefix sprout-icon:metro" 'sprout-icon:metro suffix' 'sprout-icon:purse" "data:image/webp;base64,AQID"` + " `sprout-icon:${key}`"
	const source = `<img src="sprout-icon:purse"><script>const icons=['sprout-icon:metro', "sprout-icon:purse", ` + "`sprout-icon:metro`" + `];</script>` + other
	const limit = 256 << 10
	expanded, err := ExpandIllustrations(source, limit)
	if err != nil || strings.Count(expanded, webpPrefix) != 5 || !strings.HasSuffix(expanded, other) || ShortenIllustrations(expanded) != source {
		t.Fatal("quoted reference round trip", err)
	}
	for _, input := range []string{source, expanded} {
		if got, err := ExpandIllustrations(input, len(expanded)); err != nil || got != expanded {
			t.Fatal("expansion must be stable at exact byte limit", err)
		}
	}
	if got, err := ExpandIllustrations(source, len(expanded)-1); err == nil || !strings.Contains(err.Error(), "插图过多") || got != "" {
		t.Fatal("overflow", err)
	}
	for _, name := range []string{"unknown_icon", "purse.png", "../purse", "Purse", "fake-icon", ""} {
		if got, err := ExpandIllustrations(source+`"sprout-icon:`+name+`"`, limit); err == nil || !strings.Contains(err.Error(), name) || got != "" {
			t.Fatalf("invalid name %q: %v", name, err)
		}
	}
}
