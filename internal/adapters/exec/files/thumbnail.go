package files

import (
	"bytes"
	"context"
	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	"github.com/dearsprout/sprout/internal/capabilities/imaging"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
	"image"
	_ "image/gif"
	"image/png"
	"io"
)

func (*Service) VideoThumbnails() bool { return video.Available }

// Thumbnail only decodes bounded raster images and validated MP4.
func (s *Service) Thumbnail(ctx context.Context, f workspacefs.File) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, workspacefs.MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > workspacefs.MaxFileBytes {
		return nil, workspacefs.ErrTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err == nil {
		if len(data) > media.MaxImageBytes || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
			return nil, workspacefs.ErrTooLarge
		}
		if format == "png" || format == "jpeg" {
			_, thumb, err := imaging.ImportImage(data)
			return thumb, err
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, workspacefs.ErrUnsupported
		}
		w, h := cfg.Width, cfg.Height
		if edge := max(w, h); edge > media.MaxImageThumbnailEdge {
			w = max(1, w*media.MaxImageThumbnailEdge/edge)
			h = max(1, h*media.MaxImageThumbnailEdge/edge)
		}
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
		var out bytes.Buffer
		err = png.Encode(&out, dst)
		return out.Bytes(), err
	}
	if media.ValidateVideo(data) != nil {
		return nil, workspacefs.ErrUnsupported
	}
	cover, err := video.Cover(ctx, data)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, workspacefs.ErrUnavailable
	}
	return cover, nil
}
