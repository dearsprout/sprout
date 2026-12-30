package artifacts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"

	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	MaxReferenceBytes = 10_000_000
	maxReferenceEdge  = 2048
)

func PrepareReference(data []byte) (media.ImageReference, error) {
	const invalid = tool.InputError("参考图须为完整的 JPG、PNG、WebP 或 GIF，单张不超过 10 MB，边长 1–8000，长宽比不超过 10:1，请换图重试")
	if len(data) == 0 || len(data) > MaxReferenceBytes {
		return media.ImageReference{}, invalid
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
	width, height := cfg.Width, cfg.Height
	edge := max(width, height)
	if err != nil || (kind != "jpeg" && kind != "png" && kind != "gif" && kind != "webp") || min(width, height) < 1 || edge > 8000 || edge > 10*min(width, height) {
		return media.ImageReference{}, invalid
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return media.ImageReference{}, invalid
	}
	digest := sha256.Sum256(data)
	if edge > maxReferenceEdge {
		width = (width*maxReferenceEdge + edge - 1) / edge
		height = (height*maxReferenceEdge + edge - 1) / edge
		dst := image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, image.Rect(0, 0, cfg.Width, cfg.Height), draw.Src, nil)
		var out bytes.Buffer
		if png.Encode(&out, dst) != nil || out.Len() > MaxReferenceBytes {
			return media.ImageReference{}, invalid
		}
		data, kind = out.Bytes(), "png"
	}
	return media.ImageReference{Data: data, MediaType: "image/" + kind, OriginalSHA256: hex.EncodeToString(digest[:])}, nil
}

func ImageThumbnail(data []byte, expected string) ([]byte, error) {
	if len(data) > media.MaxGeneratedImageBytes {
		return nil, media.ImageFailed("size_limit")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, media.ImageFailed("decode")
	}
	if format != expected {
		return nil, media.ImageFailed("unsupported_format")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 {
		return nil, media.ImageFailed("size_limit")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, media.ImageFailed("decode")
	}
	const maxEdge = media.MaxImageThumbnailEdge
	edge := max(config.Width, config.Height)
	width, height := config.Width, config.Height
	if edge > maxEdge {
		width, height = max(1, width*maxEdge/edge), max(1, height*maxEdge/edge)
	}
	target := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.BiLinear.Scale(target, target.Bounds(), source, source.Bounds(), draw.Src, nil)
	var output bytes.Buffer
	if err := png.Encode(&output, target); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
