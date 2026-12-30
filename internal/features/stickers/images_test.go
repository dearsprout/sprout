package stickers

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
)

func TestMatteConnectedAndSoft(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	for y := range 24 {
		for x := range 24 {
			c := color.NRGBA{255, 255, 255, 255}
			if x > 5 && x < 18 && y > 5 && y < 18 && (x == 6 || x == 17 || y == 6 || y == 17) {
				c.R = 20
			}
			im.SetNRGBA(x, y, c)
		}
	}
	im.SetNRGBA(8, 5, color.NRGBA{220, 220, 220, 255})
	if !removeBackground(im) || im.NRGBAAt(0, 0).A != 0 || im.NRGBAAt(10, 10).A != 255 || im.NRGBAAt(7, 6).A != 255 || im.NRGBAAt(8, 5).A == 0 || im.NRGBAAt(8, 5).A == 255 {
		t.Fatal("matte crossed a closed contour or failed to feather")
	}
	for y := range 24 {
		for x := range 24 {
			im.SetNRGBA(x, y, color.NRGBA{uint8(x * 10), 0, 0, 255})
		}
	}
	before := bytes.Clone(im.Pix)
	if removeBackground(im) || !bytes.Equal(im.Pix, before) {
		t.Fatal("removed gradient")
	}
}

func TestPhotoOrientationAndSize(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 1024, 256))
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, nil); err != nil {
		t.Fatal(err)
	}
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	raw := append(append([]byte{255, 216}, exif...), b.Bytes()[2:]...)
	p, err := prepare(raw, false)
	if err != nil || p.Width != 128 || p.Height != 512 || p.MediaType != "image/png" {
		t.Fatal(err, p.Width, p.Height)
	}
	if _, err := prepare(make([]byte, data.MaxInput+1), false); err == nil {
		t.Fatal("oversize accepted")
	}
}

func TestAnimatedPosters(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	frame := image.NewPaletted(image.Rect(0, 0, 640, 320), palette)
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{2, 3}}); err != nil {
		t.Fatal(err)
	}
	p, err := prepare(b.Bytes(), false)
	if err != nil || !p.Animated || p.Width != 640 || !bytes.Equal(p.bytes, b.Bytes()) {
		t.Fatal(err, p.Animated, p.Width)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(p.preview))
	if err != nil || cfg.Width != 512 || cfg.Height != 256 {
		t.Fatal(err, cfg)
	}
	if _, err := prepare(append(b.Bytes(), make([]byte, data.MaxAnimated)...), false); err == nil {
		t.Fatal("oversized animation accepted")
	}
	single, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	chunk := func(tag string, payload []byte) []byte {
		head := []byte(tag + "....")
		binary.LittleEndian.PutUint32(head[4:], uint32(len(payload)))
		return append(head, payload...)
	}
	web := []byte("RIFF....WEBP")
	web = append(web, chunk("VP8X", []byte{2, 0, 0, 0, 0, 0, 0, 0, 0, 0})...)
	web = append(web, chunk("ANIM", make([]byte, 6))...)
	for range 2 {
		hdr := make([]byte, 16)
		hdr[12] = 100
		web = append(web, chunk("ANMF", append(hdr, single[12:]...))...)
	}
	binary.LittleEndian.PutUint32(web[4:], uint32(len(web)-8))
	p, err = prepare(web, false)
	if err != nil || !p.Animated || !bytes.Equal(p.bytes, web) || p.MediaType != "image/webp" {
		t.Fatal("animated WebP", err)
	}
}
