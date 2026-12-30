package media

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
)

func TestIndependentModelImageDecodeAndPersistence(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 7, 5))); err != nil {
		t.Fatal(err)
	}
	ref, first, err := PrepareModelImage(b.Bytes())
	if err != nil || first || ref.Width != 7 || ref.Height != 5 || !bytes.Equal(ref.Data, b.Bytes()) {
		t.Fatal(ref, first, err)
	}
	raw, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	var restored ModelImage
	if err = json.Unmarshal(raw, &restored); err != nil || len(restored.Data) != 0 || restored.SHA256 != ref.SHA256 {
		t.Fatal(restored, err)
	}
	for name, data := range map[string][]byte{"empty": nil, "truncated": b.Bytes()[:33], "oversized": make([]byte, MaxImageBytes+1), "text": []byte("pretend.png")} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := PrepareModelImage(data); err == nil {
				t.Fatal("accepted invalid image")
			}
		})
	}
}

func TestIndependentModelGIFFirstFrameCanvas(t *testing.T) {
	frame := image.NewPaletted(image.Rect(2, 1, 4, 3), color.Palette{color.Transparent, color.RGBA{255, 0, 0, 255}})
	frame.SetColorIndex(2, 1, 1)
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{ColorModel: frame.Palette, Width: 8, Height: 6}}); err != nil {
		t.Fatal(err)
	}
	ref, first, err := PrepareModelImage(b.Bytes())
	if err != nil || !first || ref.MediaType != "image/png" || ref.Width != 8 || ref.Height != 6 {
		t.Fatal(ref, first, err)
	}
	decoded, err := png.Decode(bytes.NewReader(ref.Data))
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, a := decoded.At(2, 1).RGBA()
	if r != 65535 || a != 65535 {
		t.Fatal("first frame offset lost")
	}
}
