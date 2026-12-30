package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"testing"
)

func TestValidateVideo(t *testing.T) {
	// Four synthetic H.264 frames created with AVAssetWriter. No audio or external media.
	clip, err := os.ReadFile("testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateVideo(clip); err != nil {
		t.Fatal(err)
	}
	nonVideo := bytes.Clone(clip)
	pos := bytes.Index(nonVideo, []byte("vide"))
	if pos < 0 {
		t.Fatal("fixture is missing a video handler")
	}
	copy(nonVideo[pos:], "soun")
	emptyMedia := bytes.Clone(clip)
	pos = bytes.Index(emptyMedia, []byte("mdat"))
	if pos < 0 {
		t.Fatal("fixture is missing media data")
	}
	binary.BigEndian.PutUint32(emptyMedia[pos-4:pos], 8)
	badOffset := bytes.Clone(clip)
	pos = bytes.Index(badOffset, []byte("stco"))
	if pos < 0 {
		t.Fatal("fixture is missing the chunk table")
	}
	binary.BigEndian.PutUint32(badOffset[pos+12:pos+16], 1)
	for name, invalid := range map[string][]byte{
		"empty":               nil,
		"truncated":           clip[:len(clip)-2],
		"size limit":          make([]byte, MaxVideoBytes+1),
		"non-video handler":   nonVideo,
		"malformed media box": emptyMedia,
		"chunk outside media": badOffset,
		"fake file extension": []byte("this is not a video"),
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateVideo(invalid); err == nil {
				t.Fatal("invalid video accepted")
			}
		})
	}
}

func TestValidateThumbnail(t *testing.T) {
	var thumbnail, oversized bytes.Buffer
	if err := png.Encode(&thumbnail, image.NewGray(image.Rect(0, 0, 720, 405))); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&oversized, image.NewGray(image.Rect(0, 0, 2, 721))); err != nil {
		t.Fatal(err)
	}
	for _, valid := range [][]byte{nil, thumbnail.Bytes()} {
		if err := ValidateThumbnail(valid); err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range [][]byte{thumbnail.Bytes()[:33], oversized.Bytes(), make([]byte, MaxThumbnailBytes+1)} {
		if err := ValidateThumbnail(invalid); err == nil {
			t.Fatal("invalid PNG accepted")
		}
	}
}

func TestInspectVideoDisplayMetadata(t *testing.T) {
	clip, err := os.ReadFile("testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		linear        [4]int32
		width, height int
	}{
		{"landscape", [4]int32{1, 0, 0, 1}, 1920, 1080},
		{"rotate90", [4]int32{0, 1, -1, 0}, 1080, 1920},
		{"rotate180", [4]int32{-1, 0, 0, -1}, 1920, 1080},
		{"rotate270", [4]int32{0, -1, 1, 0}, 1080, 1920},
		{"missing matrix", [4]int32{}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Clone(clip)
			header := data[bytes.Index(data, []byte("tkhd"))+4:]
			for i, off := range []int{40, 44, 52, 56} {
				binary.BigEndian.PutUint32(header[off:], uint32(tc.linear[i])<<16)
			}
			binary.BigEndian.PutUint32(header[64:], 1080<<16) // translation
			binary.BigEndian.PutUint32(header[76:], 1920<<16)
			binary.BigEndian.PutUint32(header[80:], 1080<<16)
			want := VideoInfo{DurationMS: 400, Width: tc.width, Height: tc.height}
			if got, err := InspectVideo(data); err != nil || got != want {
				t.Fatalf("metadata = %+v, %v, want %+v", got, err, want)
			}
			copy(data[bytes.Index(data, []byte("mvhd")):], "free")
			want.DurationMS = 0
			if got, err := InspectVideo(data); err != nil || got != want {
				t.Fatalf("without mvhd = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestMP4VersionOneHeaders(t *testing.T) {
	header := make([]byte, 96)
	header[0] = 1
	binary.BigEndian.PutUint32(header[20:], 1000)
	binary.BigEndian.PutUint64(header[24:], 1<<32+1234)
	if got := mp4DurationMS(header); got != 1<<32+1234 {
		t.Fatalf("64-bit duration = %d", got)
	}
	binary.BigEndian.PutUint64(header[24:], ^uint64(0))
	if mp4DurationMS(header) != 0 {
		t.Fatal("unknown duration returned as known")
	}
	binary.BigEndian.PutUint32(header[56:], 1<<16)
	binary.BigEndian.PutUint32(header[64:], 0xffff0000)
	binary.BigEndian.PutUint32(header[88:], 1920<<16)
	binary.BigEndian.PutUint32(header[92:], 1080<<16)
	if w, h := mp4DisplaySize(header); w != 1080 || h != 1920 {
		t.Fatalf("version 1 size = %dx%d", w, h)
	}
}
