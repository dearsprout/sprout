package media

import (
	"bytes"

	"errors"

	"image"
	_ "image/jpeg"
	"image/png"
)

const MaxImageBytes = 12 << 20
const MaxImageThumbnailEdge = 384

var ErrUploadImageTooLarge = errors.New("image exceeds the upload size limit")

// UploadImagePNG converts formats outside the artifact store's native
// JPEG/PNG set. Like model reads, GIF conversion uses the first frame.
func UploadImagePNG(data []byte) ([]byte, error) {
	if len(data) > MaxImageBytes {
		return nil, ErrUploadImageTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "gif" && format != "webp" || !ValidImageDimensions(cfg) {
		return nil, errors.New("invalid GIF or WebP image")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("image could not be decoded")
	}
	var out uploadPNGBuffer
	if err := png.Encode(&out, source); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type uploadPNGBuffer struct{ bytes.Buffer }

func (b *uploadPNGBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > MaxImageBytes {
		return 0, ErrUploadImageTooLarge
	}
	return b.Buffer.Write(p)
}

func ValidImageDimensions(cfg image.Config) bool {
	return cfg.Width >= 1 && cfg.Height >= 1 && cfg.Width <= 16384 && cfg.Height <= 16384 &&
		int64(cfg.Width)*int64(cfg.Height) <= 24_000_000
}
