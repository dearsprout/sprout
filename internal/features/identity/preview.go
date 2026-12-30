package identity

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"bytes"
	"fmt"
	"golang.org/x/image/draw"
	"image"
	"image/png"
	"io"
)

// Preview returns a bounded PNG for small displays. It never modifies the original.
// The per-instance lock bounds concurrent full-image decoding and caches one result.
func (a *Assets) Preview(path string, size int) ([]byte, error) {
	if size < 32 || size > 256 {
		return nil, fmt.Errorf("%w: avatar size must be 32..256", recorderr.ErrInvalid)
	}
	a.previewMu.Lock()
	defer a.previewMu.Unlock()
	if a.previewPath == path && a.previewSize == size && a.previewData != nil {
		return a.previewData, nil
	}
	file, _, err := a.OpenImage(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxImageSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxImageSize {
		return nil, fmt.Errorf("%w: avatar too large", recorderr.ErrInvalid)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, fmt.Errorf("%w: invalid avatar dimensions", recorderr.ErrInvalid)
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid avatar image", recorderr.ErrInvalid)
	}
	target := image.NewNRGBA(image.Rect(0, 0, size, size))
	w, h := cfg.Width*size/max(cfg.Width, cfg.Height), cfg.Height*size/max(cfg.Width, cfg.Height)
	w, h = max(1, w), max(1, h)
	rect := image.Rect((size-w)/2, (size-h)/2, (size-w)/2+w, (size-h)/2+h)
	draw.CatmullRom.Scale(target, rect, source, source.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	if err = png.Encode(&out, target); err != nil {
		return nil, err
	}
	a.previewPath, a.previewSize, a.previewData = path, size, out.Bytes()
	return a.previewData, nil
}
