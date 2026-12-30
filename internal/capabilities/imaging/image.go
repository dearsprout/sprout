// Package imaging decodes uploaded images and produces display thumbnails.
package imaging

import (
	"bytes"
	"encoding/binary"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/jpeg"
	"image/png"
)

func decodeImage(data []byte) (image.Image, string, error) {
	if len(data) == 0 || len(data) > media.MaxImageBytes {
		return nil, "", errors.New("image must be between 1 byte and 12 MiB")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || !media.ValidImageDimensions(cfg) {
		return nil, "", errors.New("image must be PNG or JPEG, at most 24 megapixels and 16384 pixels per edge")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", errors.New("image could not be decoded")
	}
	return source, format, nil
}

// ImageCanvas returns a writable copy in the same display orientation as the thumbnail.
func ImageCanvas(data []byte) (*image.NRGBA, error) {
	source, _, err := decodeImage(data)
	if err != nil {
		return nil, err
	}
	canvas := image.NewNRGBA(source.Bounds())
	draw.Draw(canvas, canvas.Bounds(), source, source.Bounds().Min, draw.Src)
	return orientImage(canvas, jpegOrientation(data)), nil
}

// ImportImage validates dimensions before decoding and produces a bounded PNG
// thumbnail. The original bytes remain available for download.
func ImportImage(data []byte) (string, []byte, error) {
	source, format, err := decodeImage(data)
	if err != nil {
		return "", nil, err
	}
	w, h := source.Bounds().Dx(), source.Bounds().Dy()
	if edge := max(w, h); edge > media.MaxImageThumbnailEdge {
		w, h = max(1, w*media.MaxImageThumbnailEdge/edge), max(1, h*media.MaxImageThumbnailEdge/edge)
	}
	target := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(target, target.Bounds(), source, source.Bounds(), draw.Src, nil)
	oriented := orientImage(target, jpegOrientation(data))
	var thumb bytes.Buffer
	if err := png.Encode(&thumb, oriented); err != nil {
		return "", nil, err
	}
	return "image/" + format, thumb.Bytes(), nil
}

// Only the primary EXIF IFD orientation is relevant. Ignore absent or malformed
// metadata; offsets and segment lengths are checked before every slice.
func jpegOrientation(data []byte) int {
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for pos := 2; pos < len(data); {
		if data[pos] != 0xff {
			return 1
		}
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos >= len(data) {
			return 1
		}
		marker := data[pos]
		pos++
		if marker == 0xda || marker == 0xd9 {
			return 1
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if pos+2 > len(data) {
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if size < 2 || size > len(data)-pos {
			return 1
		}
		body := data[pos+2 : pos+size]
		pos += size
		if marker != 0xe1 || len(body) < 14 || !bytes.Equal(body[:6], []byte("Exif\x00\x00")) {
			continue
		}
		tiff := body[6:]
		var order binary.ByteOrder
		switch string(tiff[:2]) {
		case "II":
			order = binary.LittleEndian
		case "MM":
			order = binary.BigEndian
		default:
			return 1
		}
		if order.Uint16(tiff[2:4]) != 42 {
			return 1
		}
		offset := uint64(order.Uint32(tiff[4:8]))
		if offset > uint64(len(tiff)-2) {
			return 1
		}
		count := int(order.Uint16(tiff[offset : offset+2]))
		start := int(offset) + 2
		if count > (len(tiff)-start)/12 {
			return 1
		}
		for i := 0; i < count; i++ {
			entry := tiff[start+i*12 : start+(i+1)*12]
			if order.Uint16(entry[:2]) == 0x0112 && order.Uint16(entry[2:4]) == 3 && order.Uint32(entry[4:8]) == 1 {
				value := int(order.Uint16(entry[8:10]))
				if value >= 1 && value <= 8 {
					return value
				}
				return 1
			}
		}
	}
	return 1
}

func orientImage(source *image.NRGBA, orientation int) *image.NRGBA {
	if orientation <= 1 || orientation > 8 {
		return source
	}
	w, h := source.Bounds().Dx(), source.Bounds().Dy()
	tw, th := w, h
	if orientation >= 5 {
		tw, th = h, w
	}
	target := image.NewNRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := x, y
			switch orientation {
			case 2:
				dx = w - 1 - x
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dy = h - 1 - y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			target.SetNRGBA(dx, dy, source.NRGBAAt(x, y))
		}
	}
	return target
}
