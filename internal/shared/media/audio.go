package media

import "encoding/binary"

const MaxAudioBytes = 32 << 20

// InspectAudio identifies an encoded file by its contents. An empty type
// means unsupported or invalid. A zero duration means unknown.
func InspectAudio(data []byte) (mediaType string, durationMS int64) {
	if len(data) < 12 || len(data) > MaxAudioBytes {
		return "", 0
	}
	if string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		if ms, ok := waveDuration(data); ok {
			return "audio/wav", ms
		}
	} else if ValidMP3(data) {
		return "audio/mpeg", 0
	} else if ms, ok := audioMP4(data); ok {
		return "audio/mp4", ms
	}
	return "", 0
}

func waveDuration(data []byte) (int64, bool) {
	le := binary.LittleEndian
	end := int64(le.Uint32(data[4:])) + 8
	if end < 12 || end > int64(len(data)) {
		return 0, false
	}
	var rate, size int64
	for chunks := data[12:end]; len(chunks) >= 8; {
		n := int64(le.Uint32(chunks[4:]))
		if n > int64(len(chunks)-8) {
			return 0, false
		}
		switch string(chunks[:4]) {
		case "fmt ":
			format := chunks[8 : 8+n]
			if n < 16 || le.Uint16(format) == 0 || le.Uint16(format[2:]) == 0 || le.Uint32(format[4:]) == 0 || le.Uint16(format[12:]) == 0 {
				return 0, false
			}
			rate = int64(le.Uint32(format[8:]))
		case "data":
			size = n
		}
		if size > 0 && rate > 0 {
			return size * 1000 / rate, true
		}
		if 8+n >= int64(len(chunks)) {
			break
		}
		chunks = chunks[8+n+(n&1):]
	}
	return 0, false
}

func audioMP4(data []byte) (int64, bool) {
	var brand, samples, sound bool
	var movie []byte
	var duration, trackDuration int64
	if !walkMP4(data, func(kind string, body []byte) bool {
		switch kind {
		case "ftyp":
			if brand || len(body) < 8 || len(body)%4 != 0 {
				return false
			}
			brand = string(body[:4]) == "M4A " || isMP4FileType(body)
		case "moov":
			if movie != nil {
				return false
			}
			movie = body
		case "mdat":
			samples = samples || len(body) > 0
		}
		return true
	}) || !brand || !samples || movie == nil {
		return 0, false
	}
	// Inspect every track, including those after the first audio track.
	ok := walkMP4(movie, func(kind string, body []byte) bool {
		switch kind {
		case "mvhd":
			duration = mp4DurationMS(body)
		case "trak":
			return walkMP4(body, func(kind string, track []byte) bool {
				if kind != "mdia" {
					return true
				}
				var audio bool
				var ms int64
				if !walkMP4(track, func(kind string, part []byte) bool {
					switch kind {
					case "hdlr":
						if len(part) < 12 || string(part[8:12]) == "vide" {
							return false
						}
						audio = string(part[8:12]) == "soun"
					case "mdhd":
						ms = mp4DurationMS(part)
					}
					return true
				}) {
					return false
				}
				if audio {
					sound = true
					trackDuration = max(trackDuration, ms)
				}
				return true
			})
		}
		return true
	})
	if duration == 0 {
		duration = trackDuration
	}
	return duration, ok && sound && SelfContainedVideo(data)
}
