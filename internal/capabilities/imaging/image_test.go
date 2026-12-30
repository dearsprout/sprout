package imaging

import (
	"bytes"
	"encoding/binary"
	"github.com/dearsprout/sprout/internal/shared/media"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestImportImageValidation(t *testing.T) {
	for _, format := range []string{"png", "jpeg"} {
		var input bytes.Buffer
		source := image.NewNRGBA(image.Rect(0, 0, 800, 400))
		var err error
		if format == "png" {
			err = png.Encode(&input, source)
		} else {
			err = jpeg.Encode(&input, source, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		typ, thumb, err := ImportImage(input.Bytes())
		if err != nil || typ != "image/"+format {
			t.Fatalf("%s: %s %v", format, typ, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(thumb))
		if err != nil || cfg.Width != 384 || cfg.Height != 192 {
			t.Fatalf("thumbnail: %+v %v", cfg, err)
		}
		if _, _, err := ImportImage(input.Bytes()[:len(input.Bytes())/2]); err == nil {
			t.Fatal("truncated image accepted")
		}
	}
	var valid bytes.Buffer
	if err := png.Encode(&valid, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	huge := bytes.Clone(valid.Bytes())
	binary.BigEndian.PutUint32(huge[16:20], 16384)
	binary.BigEndian.PutUint32(huge[20:24], 16384)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	for _, data := range [][]byte{nil, []byte("<svg></svg>"), make([]byte, media.MaxImageBytes+1), huge} {
		if _, _, err := ImportImage(data); err == nil {
			t.Fatal("invalid/oversized image accepted")
		}
	}
}

func TestImageEXIFOrientation(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			source.SetNRGBA(x, y, color.NRGBA{R: uint8(1 + y*3 + x), A: 255})
		}
	}
	expected := [][]uint8{{1, 2, 3, 4, 5, 6}, {3, 2, 1, 6, 5, 4}, {6, 5, 4, 3, 2, 1}, {4, 5, 6, 1, 2, 3}, {1, 4, 2, 5, 3, 6}, {4, 1, 5, 2, 6, 3}, {6, 3, 5, 2, 4, 1}, {3, 6, 2, 5, 1, 4}}
	for orientation := 1; orientation <= 8; orientation++ {
		got := orientImage(source, orientation)
		var values []uint8
		for y := 0; y < got.Bounds().Dy(); y++ {
			for x := 0; x < got.Bounds().Dx(); x++ {
				values = append(values, color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA).R)
			}
		}
		if !bytes.Equal(values, expected[orientation-1]) {
			t.Fatalf("orientation %d: %v", orientation, values)
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, source, nil); err != nil {
		t.Fatal(err)
	}
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		tiff := make([]byte, 26)
		if order == binary.LittleEndian {
			copy(tiff, "II")
		} else {
			copy(tiff, "MM")
		}
		order.PutUint16(tiff[2:], 42)
		order.PutUint32(tiff[4:], 8)
		order.PutUint16(tiff[8:], 1)
		order.PutUint16(tiff[10:], 0x0112)
		order.PutUint16(tiff[12:], 3)
		order.PutUint32(tiff[14:], 1)
		order.PutUint16(tiff[18:], 6)
		app := append([]byte("Exif\x00\x00"), tiff...)
		header := []byte{0xff, 0xe1, 0, 0}
		binary.BigEndian.PutUint16(header[2:], uint16(len(app)+2))
		data := append(bytes.Clone(raw.Bytes()[:2]), header...)
		data = append(data, app...)
		data = append(data, raw.Bytes()[2:]...)
		if jpegOrientation(data) != 6 {
			t.Fatal("orientation metadata not read")
		}
		canvas, err := ImageCanvas(data)
		if err != nil || canvas.Bounds() != image.Rect(0, 0, 2, 3) {
			t.Fatalf("rotated image canvas: %v %v", canvas, err)
		}
		_, thumb, err := ImportImage(data)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(thumb))
		if err != nil || cfg.Width != 2 || cfg.Height != 3 {
			t.Fatalf("rotated thumbnail %+v %v", cfg, err)
		}
		for n := 0; n < len(data); n++ {
			_ = jpegOrientation(data[:n])
		}
		// Bogus IFD pointer must not escape the segment or allocate by its value.
		order.PutUint32(data[16:20], 0xffffffff)
		if jpegOrientation(data) != 1 {
			t.Fatal("invalid IFD accepted")
		}
	}
}
