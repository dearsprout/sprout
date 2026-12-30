package chromium

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestStickerSVG(t *testing.T) {
	for _, bad := range []string{`<script>alert(1)</script>`, `<image href="https://example.invalid/a"/>`, `<use href="file:///a"/>`, `<g onclick="test()"/>`, `<foreignObject/>`} {
		if checkSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg">`+bad+`</svg>`)) == nil {
			t.Fatal(bad)
		}
	}
	path := os.Getenv("SPROUT_TEST_CHROMIUM")
	if path == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for offline text rasterization")
	}
	l := New(Config{Executable: path, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	body, err := l.RenderSVG(t.Context(), []byte(`<svg viewBox="0 0 200 200"><text x="10" y="120" font-size="82" fill="red">你好</text></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(body))
	if err != nil || im.Bounds().Dx() != 512 || im.Bounds().Dy() != 512 {
		t.Fatal(err)
	}
	var left, right, alpha int
	for y := range 512 {
		for x := range 512 {
			r, g, b, a := im.At(x, y).RGBA()
			if a == 0 {
				alpha++
			} else if r > 50000 && g < 5000 && b < 5000 {
				if x < 240 {
					left++
				} else {
					right++
				}
			}
		}
	}
	if left < 500 || right < 500 || alpha < 150000 {
		t.Fatal("Chinese glyphs / transparency missing", left, right, alpha)
	}
}
