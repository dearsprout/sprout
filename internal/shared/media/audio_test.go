package media

import (
	"encoding/binary"
	"testing"
)

func TestInspectAudio(t *testing.T) {
	box := func(kind string, payload ...string) string {
		s := "\x00\x00\x00\x00" + kind
		for _, p := range payload {
			s += p
		}
		return string(binary.BigEndian.AppendUint32(nil, uint32(len(s)))) + s[4:]
	}
	movie := func(tracks ...string) []byte {
		header := make([]byte, 20)
		binary.BigEndian.PutUint32(header[12:], 48000)
		binary.BigEndian.PutUint32(header[16:], 72000)
		moov := box("mvhd", string(header))
		for _, kind := range tracks {
			moov += box("trak", box("mdia", box("hdlr", string(make([]byte, 8)), kind)))
		}
		return []byte(box("ftyp", "M4A \x00\x00\x00\x00") + box("moov", moov) + box("mdat", "sample"))
	}
	frame := "\xff\xfb\x90\x00" + string(make([]byte, 413))
	tag := "ID3\x04\x00\x00\x00\x00\x00\x00"
	for _, tc := range []struct {
		body []byte
		kind string
		ms   int64
	}{
		{[]byte(frame + frame), "audio/mpeg", 0}, {[]byte(tag + frame + frame), "audio/mpeg", 0},
		{movie("soun"), "audio/mp4", 1500}, {movie("soun", "vide"), "", 0}, {movie("vide", "soun"), "", 0},
		{movie("vide"), "", 0}, {[]byte(tag), "", 0}, {[]byte("RIFF0000WAVE"), "", 0},
		{[]byte("not an mp3 file"), "", 0}, {movie("soun")[:35], "", 0},
	} {
		if got, ms := InspectAudio(tc.body); got != tc.kind || ms != tc.ms {
			t.Fatalf("got (%s,%d), want (%s,%d)", got, ms, tc.kind, tc.ms)
		}
	}
}
