package media

import (
	"bytes"
	"encoding/binary"
)

// ValidMP3 checks complete MPEG Layer III frames rather than accepting an
// extension or an ID3 header alone. The player handles audio decoding.
func ValidMP3(data []byte) bool {
	if bytes.HasPrefix(data, []byte("ID3")) {
		if len(data) < 10 || data[3] < 2 || data[3] > 4 {
			return false
		}
		size := 0
		for _, digit := range data[6:10] {
			if digit&0x80 != 0 {
				return false
			}
			size = size<<7 | int(digit)
		}
		if size > len(data)-10 {
			return false
		}
		footer := data[3] == 4 && data[5]&0x10 != 0
		data = data[10+size:]
		if footer {
			if len(data) < 10 || !bytes.HasPrefix(data, []byte("3DI")) {
				return false
			}
			data = data[10:]
		}
	}
	return hasMP3Frames(data)
}

func hasMP3Frames(data []byte) bool {
	var frames int
	var firstFormat uint32
	for len(data) > 0 && !(len(data) == 128 && bytes.HasPrefix(data, []byte("TAG"))) {
		if len(data) < 4 {
			return false
		}
		header := binary.BigEndian.Uint32(data)
		length := mp3FrameSize(header)
		const formatMask = 3<<19 | 3<<10
		format := header & formatMask
		if length == 0 || length > len(data) || (frames > 0 && firstFormat != format) {
			return false
		}
		firstFormat = format
		data = data[length:]
		frames++
	}
	return frames >= 2
}

func mp3FrameSize(header uint32) int {
	version, layer := header>>19&3, header>>17&3
	bitrate, rate := header>>12&15, header>>10&3
	if header>>21 != 0x7ff || version == 1 || layer != 1 || bitrate == 0 || bitrate == 15 || rate == 3 {
		return 0
	}
	sampleRate := [3]int{44100, 48000, 32000}[rate]
	rates := [15]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
	coefficient := 72000
	switch version {
	case 0:
		sampleRate /= 4
	case 2:
		sampleRate /= 2
	case 3:
		coefficient = 144000
		rates = [15]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	}
	return coefficient*rates[bitrate]/sampleRate + int(header>>9&1)
}
