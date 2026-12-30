package dynamic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"maps"
	"regexp"
	"slices"
	"strings"

	d "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
)

type ImageStore interface {
	CheckImageCapacity(context.Context, string) error
	AppImage(context.Context, string, string, bool) ([]byte, error)
	SaveAppImage(context.Context, string, string, []byte, []byte) error
}

var imageID = regexp.MustCompile("^[a-f0-9]{32}$")

func (s Services) references(ctx context.Context, app string, ids []string) ([]media.ImageReference, error) {
	var refs []media.ImageReference
	for _, id := range ids {
		if !imageID.MatchString(id) || s.Images == nil {
			return nil, d.ErrOperationFailed
		}
		body, err := s.Images.AppImage(ctx, app, id, false)
		if err != nil {
			return nil, d.ErrOperationFailed
		}
		digest := sha256.Sum256(body)
		refs = append(refs, media.ImageReference{MediaType: "image/jpeg", Data: body, OriginalSHA256: hex.EncodeToString(digest[:])})
	}
	return refs, nil
}

func (s Services) generate(ctx context.Context, app, key, prompt string, ids []string) (map[string]any, error) {
	refs, err := s.references(ctx, app, ids)
	if err != nil {
		return nil, err
	}
	if s.Generate == nil || s.Images == nil {
		return nil, nil
	}
	if err := s.Images.CheckImageCapacity(ctx, app); err != nil {
		return nil, err
	}
	body, err := s.Generate(ctx, media.ImageRequest{Prompt: prompt, Key: key, References: refs, Format: "jpeg"})
	if err != nil {
		return nil, err
	}
	if len(body) > media.MaxGeneratedImageBytes {
		return failure("invalid"), nil
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 || min(cfg.Width, cfg.Height) < 1 {
		return failure("invalid"), nil
	}
	src, err := jpeg.Decode(bytes.NewReader(body))
	if err != nil {
		return failure("invalid"), nil
	}
	factor := max(320, cfg.Width, cfg.Height)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, cfg.Width*320/factor), max(1, cfg.Height*320/factor)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var preview bytes.Buffer
	for _, quality := range []int{78, 55, 32} {
		preview.Reset()
		if jpeg.Encode(&preview, dst, &jpeg.Options{Quality: quality}) != nil {
			return failure("invalid"), nil
		}
		if preview.Len() <= 48<<10 {
			break
		}
	}
	if preview.Len() > 48<<10 {
		return failure("invalid"), nil
	}
	if err := s.Images.SaveAppImage(ctx, app, key, body, preview.Bytes()); err != nil {
		if errors.Is(err, d.ErrImageFull) {
			return map[string]any{"status": "failed", "code": "quota", "reason": "应用图片已存满"}, nil
		}
		return nil, err
	}
	return map[string]any{"imageId": key}, nil
}

func expandImages(ctx context.Context, raw json.RawMessage, read func(context.Context, string) ([]byte, error)) (json.RawMessage, error) {
	if !bytes.Contains(raw, []byte("sprout-image:")) {
		return raw, nil
	}
	var root any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&root) != nil {
		return nil, d.ErrOperationFailed
	}
	left := d.MaxResult - len(raw)
	cache := map[string]string{}
	var visit func(any) any
	visit = func(x any) any {
		switch v := x.(type) {
		case []any:
			for i, y := range v {
				v[i] = visit(y)
			}
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(v)) {
				v[k] = visit(v[k])
			}
		case string:
			id, ok := strings.CutPrefix(v, "sprout-image:")
			if !ok {
				return v
			}
			if !imageID.MatchString(id) || left < 1 {
				return ""
			}
			url, known := cache[id]
			if !known && len(cache) < 32 {
				if read == nil {
					url = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
				} else if b, err := read(ctx, id); err == nil && len(b) > 0 && len(b) <= 48<<10 {
					url = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
				}
				cache[id] = url
			}
			if len(url) > left {
				return ""
			}
			left -= len(url)
			return url
		}
		return x
	}
	out, err := json.Marshal(visit(root))
	if err != nil || len(out) > d.MaxResult {
		return nil, d.ErrOperationFailed
	}
	return out, nil
}
