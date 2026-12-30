// Package media validates the formats accepted by artifact storage.
package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/png"
	"math"
)

const (
	MaxVideoBytes     = 32 << 20
	MaxThumbnailBytes = 1 << 20
	MaxThumbnailEdge  = 720
)

var (
	ErrVideoTime   = errors.New("invalid video time")
	errVideoSize   = errors.New("MP4 must be between 1 byte and 32 MiB")
	errVideoFormat = errors.New("invalid MP4 container")
	errVideoTrack  = errors.New("MP4 must contain a populated video track")
	errThumbnail   = errors.New("thumbnail must be a valid PNG up to 720 pixels on each side and 1 MiB")
)

// ValidateVideo checks the container, sample descriptions and presence of video
// samples. Playback and codec support remain the responsibility of the player.
func ValidateVideo(data []byte) error {
	_, err := InspectVideo(data)
	return err
}

// VideoInfo holds optional presentation metadata. Zero values mean unknown.
type VideoInfo struct {
	DurationMS    int64
	Width, Height int
}

// InspectVideo extracts metadata during validation. Only a video track with
// verified samples can supply the display size, even in a fragmented movie.
func InspectVideo(data []byte) (VideoInfo, error) {
	if len(data) == 0 || len(data) > MaxVideoBytes {
		return VideoInfo{}, errVideoSize
	}
	var hasBrand, hasMovie bool
	var movie []byte
	var mediaData []mp4Extent
	if !walkMP4At(data, func(kind string, body []byte, offset, header int) bool {
		switch kind {
		case "ftyp":
			if hasBrand || !isMP4FileType(body) {
				return false
			}
			hasBrand = true
		case "mdat":
			if len(body) > 0 {
				start := offset + header
				mediaData = append(mediaData, mp4Extent{uint64(start), uint64(start + len(body))})
			}
		case "moov":
			if hasMovie {
				return false
			}
			hasMovie, movie = true, body
		}
		return true
	}) || !hasBrand || !hasMovie {
		return VideoInfo{}, errVideoFormat
	}
	if len(mediaData) == 0 {
		return VideoInfo{}, errVideoTrack
	}

	videoTracks := make(map[uint32][]byte)
	defaults := make(map[uint32]uint32)
	var selected []byte
	var info VideoInfo
	if !walkMP4(movie, func(kind string, body []byte) bool {
		switch kind {
		case "mvhd":
			info.DurationMS = mp4DurationMS(body)
		case "trak":
			header, samples, valid := mp4VideoTrack(body, mediaData)
			if id := mp4TrackID(header); valid && id != 0 {
				videoTracks[id] = header
				if samples && selected == nil {
					selected = header
				}
			}
		case "mvex":
			return walkMP4(body, func(kind string, box []byte) bool {
				if kind != "trex" {
					return true
				}
				if len(box) < 24 {
					return false
				}
				defaults[binary.BigEndian.Uint32(box[4:8])] = binary.BigEndian.Uint32(box[16:20])
				return true
			})
		}
		return true
	}) {
		return VideoInfo{}, errVideoFormat
	}
	if selected == nil && len(videoTracks) > 0 {
		if !walkMP4At(data, func(kind string, body []byte, offset, _ int) bool {
			if kind == "moof" {
				return walkMP4(body, func(kind string, body []byte) bool {
					if kind == "traf" && selected == nil {
						id := mp4VideoFragment(body, videoTracks, defaults, mediaData, uint64(offset))
						selected = videoTracks[id]
					}
					return true
				})
			}
			return true
		}) {
			return VideoInfo{}, errVideoFormat
		}
	}
	if selected == nil {
		return VideoInfo{}, errVideoTrack
	}
	info.Width, info.Height = mp4DisplaySize(selected)
	return info, nil
}

func ValidateThumbnail(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if len(data) > MaxThumbnailBytes {
		return errThumbnail
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 ||
		config.Width > MaxThumbnailEdge || config.Height > MaxThumbnailEdge {
		return errThumbnail
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return errThumbnail
	}
	return nil
}

func mp4DurationMS(header []byte) int64 {
	var scale, ticks uint64
	switch {
	case len(header) >= 20 && header[0] == 0:
		scale = uint64(binary.BigEndian.Uint32(header[12:16]))
		ticks = uint64(binary.BigEndian.Uint32(header[16:20]))
		if ticks == math.MaxUint32 {
			return 0
		}
	case len(header) >= 32 && header[0] == 1:
		scale = uint64(binary.BigEndian.Uint32(header[20:24]))
		ticks = binary.BigEndian.Uint64(header[24:32])
	}
	if scale == 0 || ticks > math.MaxInt64/1000 {
		return 0
	}
	return int64(ticks * 1000 / scale)
}

// tkhd stores the untransformed size and the linear part of the display
// matrix in 16.16 fixed point. Translation moves the frame but does not
// change its bounding box. A quarter turn exchanges width and height.
func mp4DisplaySize(header []byte) (int, int) {
	var matrix []byte
	switch {
	case len(header) >= 84 && header[0] == 0:
		matrix = header[40:]
	case len(header) >= 96 && header[0] == 1:
		matrix = header[52:]
	default:
		return 0, 0
	}
	w := float64(binary.BigEndian.Uint32(matrix[36:])) / 65536
	h := float64(binary.BigEndian.Uint32(matrix[40:])) / 65536
	coefficient := func(offset int) float64 {
		return float64(int32(binary.BigEndian.Uint32(matrix[offset:]))) / 65536
	}
	a, b, c, d := coefficient(0), coefficient(4), coefficient(12), coefficient(16)
	if w == 0 || h == 0 || a*d == b*c {
		return 0, 0
	}
	width := math.Round(math.Abs(a)*w + math.Abs(c)*h)
	height := math.Round(math.Abs(b)*w + math.Abs(d)*h)
	if width < 1 || height < 1 || width > math.MaxInt32 || height > math.MaxInt32 {
		return 0, 0
	}
	return int(width), int(height)
}

func isMP4FileType(data []byte) bool {
	if len(data) < 8 || len(data)%4 != 0 {
		return false
	}
	for i := 0; i+4 <= len(data); i += 4 {
		if i == 4 { // minor version
			continue
		}
		brand := string(data[i : i+4])
		switch brand {
		case "isom", "mp41", "mp42", "avc1", "av01", "M4V ", "dash", "cmfc", "cmfs":
			return true
		}
		if brand[:3] == "iso" && brand[3] >= '0' && brand[3] <= '9' {
			return true
		}
	}
	return false
}

// walkMP4 visits a bounded set of boxes at one level, with no recursive descent
// into unrecognized metadata. The caller selects the expected tree levels.
func walkMP4(data []byte, visit func(string, []byte) bool) bool {
	return walkMP4At(data, func(kind string, body []byte, _, _ int) bool { return visit(kind, body) })
}

func walkMP4At(data []byte, visit func(string, []byte, int, int) bool) bool {
	sourceSize := len(data)
	for remaining := 8192; len(data) > 0; remaining-- {
		if remaining == 0 || len(data) < 8 {
			return false
		}
		header := 8
		size := uint64(binary.BigEndian.Uint32(data))
		switch size {
		case 0:
			size = uint64(len(data))
		case 1:
			if len(data) < 16 {
				return false
			}
			header, size = 16, binary.BigEndian.Uint64(data[8:])
		}
		if size < uint64(header) || size > uint64(len(data)) {
			return false
		}
		if !visit(string(data[4:8]), data[header:int(size)], sourceSize-len(data), header) {
			return false
		}
		data = data[int(size):]
	}
	return true
}

func mp4VideoTrack(trak []byte, mediaData []mp4Extent) ([]byte, bool, bool) {
	var header []byte
	var video bool
	var table []byte
	if !walkMP4(trak, func(kind string, body []byte) bool {
		switch kind {
		case "tkhd":
			header = body
		case "mdia":
			return walkMP4(body, func(kind string, body []byte) bool {
				switch kind {
				case "hdlr":
					video = len(body) >= 12 && string(body[8:12]) == "vide"
				case "minf":
					return walkMP4(body, func(kind string, body []byte) bool {
						if kind == "stbl" {
							table = body
						}
						return true
					})
				}
				return true
			})
		}
		return true
	}) || !video || table == nil {
		return nil, false, false
	}
	samples, valid := mp4VideoSamples(table, mediaData)
	return header, samples, valid
}

func mp4TrackID(data []byte) uint32 {
	if len(data) >= 16 && data[0] == 0 {
		return binary.BigEndian.Uint32(data[12:])
	}
	if len(data) >= 24 && data[0] == 1 {
		return binary.BigEndian.Uint32(data[20:])
	}
	return 0
}

// SelfContainedVideo applies only when opening a validated movie in a decoder.
// Reject reference movies and all non-local data references, including in audio
// tracks. Independently require the native decoder to prohibit external media.
func SelfContainedVideo(data []byte) bool {
	return localVideoBoxes(data, []string{"moov", "trak", "mdia", "minf", "dinf", "dref"})
}

func localVideoBoxes(data []byte, path []string) bool {
	return walkMP4(data, func(kind string, body []byte) bool {
		if kind == "rmra" || kind == "rdrf" {
			return false
		}
		if kind != path[0] {
			return true
		}
		if len(path) > 1 {
			return localVideoBoxes(body, path[1:])
		}
		if len(body) < 8 {
			return false
		}
		count := binary.BigEndian.Uint32(body[4:])
		var entries uint32
		ok := walkMP4(body[8:], func(kind string, ref []byte) bool {
			entries++
			return kind == "url " && len(ref) == 4 && binary.BigEndian.Uint32(ref) == 1
		})
		return ok && entries == count && entries > 0
	})
}
