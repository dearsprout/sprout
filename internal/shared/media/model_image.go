package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"image"
	"image/draw"
	_ "image/gif"
	"image/png"
)

// ModelImage is a private snapshot reference. Data exists only
// while constructing an inference request, never in a persisted checkpoint.
type ModelImage struct {
	Source    string `json:"source,omitempty"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"mediaType"`
	Bytes     int    `json:"bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Data      []byte `json:"-"`
}

// PrepareModelImage validates the whole image after a bounded dimension check.
// GIF is sent as a static first-frame PNG, explicitly described by the caller.
// Other supported formats preserve their original bytes.
func PrepareModelImage(data []byte) (ModelImage, bool, error) {
	if len(data) == 0 || len(data) > MaxImageBytes {
		return ModelImage{}, false, errors.New("image exceeds the 12 MiB limit")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif" && format != "webp") ||
		cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
		return ModelImage{}, false, errors.New("image format or dimensions are unsupported")
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ModelImage{}, false, errors.New("image could not be decoded")
	}
	firstFrame := format == "gif"
	if firstFrame {
		canvas := image.NewNRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
		draw.Draw(canvas, decoded.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
		var out bytes.Buffer
		if err := png.Encode(&out, canvas); err != nil || out.Len() > MaxImageBytes {
			return ModelImage{}, false, errors.New("image frame could not be encoded within the limit")
		}
		data, format = out.Bytes(), "png"
	}
	sum := sha256.Sum256(data)
	return ModelImage{SHA256: hex.EncodeToString(sum[:]), MediaType: "image/" + format, Bytes: len(data), Width: cfg.Width, Height: cfg.Height, Data: data}, firstFrame, nil
}

func ValidModelImage(ref ModelImage, data []byte) bool {
	if len(data) != ref.Bytes || len(data) == 0 || len(data) > MaxImageBytes {
		return false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && (format == "png" || format == "jpeg" || format == "webp") &&
		ref.MediaType == "image/"+format && cfg.Width == ref.Width && cfg.Height == ref.Height &&
		cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 16384 && cfg.Height <= 16384 && int64(cfg.Width)*int64(cfg.Height) <= 24_000_000
}
