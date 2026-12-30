// Package preview builds persistent, read-only page previews for app cards.
package preview

import (
	"bytes"
	"context"

	"errors"
	"fmt"
	"image"
	"image/png"
	"sync"
	"time"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"golang.org/x/image/draw"
)

type Service struct {
	store    appsdata.PreviewStore
	renderer appsdata.PreviewRenderer
	slots    chan struct{}
	mu       sync.Mutex
	pending  map[string]time.Time
	wake     chan struct{}
}

func New(store appsdata.PreviewStore, renderer appsdata.PreviewRenderer) *Service {
	return &Service{store: store, renderer: renderer, slots: make(chan struct{}, 1),
		pending: make(map[string]time.Time), wake: make(chan struct{}, 1)}
}

func (s *Service) available() bool {
	if live, ok := s.renderer.(interface{ Available() bool }); ok {
		return live.Available()
	}
	return s.renderer != nil
}

func (s *Service) Image(ctx context.Context, id string, variant appsdata.PreviewVariant) (appsdata.PreviewImage, error) {
	return s.image(ctx, id, variant, "")
}

const budget = 25 * time.Second

// A background batch is pinned to one version. A request follows the latest
// version across the queue and can outlive the client once capture starts.
func (s *Service) image(ctx context.Context, id string, variant appsdata.PreviewVariant, version string) (appsdata.PreviewImage, error) {
	if !variant.Valid() {
		return appsdata.PreviewImage{}, recorderr.ErrInvalid
	}
	deadline := time.Now().Add(budget)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	// Read the active source before any cache access, including after archive/delete.
	source, key, err := s.source(ctx, id, variant)
	if err != nil {
		return appsdata.PreviewImage{}, err
	}
	if version != "" && version != source.Version {
		return appsdata.PreviewImage{}, appsdata.ErrPreviewChanged
	}
	if cached, err := s.cached(ctx, id, variant, key); err != nil || cached.Key != "" {
		return cached, err
	}
	if !s.available() {
		return appsdata.PreviewImage{}, appsdata.ErrPreviewUnavailable
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return appsdata.PreviewImage{}, ctx.Err()
	}
	// Another request may have rendered or the app may have changed while waiting.
	source, key, err = s.source(ctx, id, variant)
	if err != nil {
		return appsdata.PreviewImage{}, err
	}
	if version != "" && version != source.Version {
		return appsdata.PreviewImage{}, appsdata.ErrPreviewChanged
	}
	if cached, err := s.cached(ctx, id, variant, key); err != nil || cached.Key != "" {
		return cached, err
	}
	if err := ctx.Err(); err != nil {
		return appsdata.PreviewImage{}, err
	}
	// Queueing and cache reads belong to the client. Once rendering starts,
	// finish it under the original server budget even if the card scrolls away.
	if version == "" {
		var finish context.CancelFunc
		ctx, finish = context.WithDeadline(context.WithoutCancel(ctx), deadline)
		defer finish()
	}
	data, err := s.renderer.RenderAppPreview(ctx, source, variant)
	if err != nil {
		return appsdata.PreviewImage{}, fmt.Errorf("%w: %w", appsdata.ErrPreviewUnavailable, err)
	}
	card, err := previewCard(data, variant)
	if err != nil {
		return appsdata.PreviewImage{}, fmt.Errorf("%w: %w", appsdata.ErrPreviewUnavailable, err)
	}
	result := appsdata.PreviewImage{Key: key, PNG: card}
	if err := s.store.SaveAppPreview(ctx, id, variant, source.Version, result, data); err != nil {
		return appsdata.PreviewImage{}, err
	}
	return result, nil
}

func previewCard(data []byte, variant appsdata.PreviewVariant) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || len(data) > appsdata.PreviewSourceLimit {
		return nil, errors.New("invalid preview source")
	}
	if variant.Layout == "phone" {
		// Chromium already clipped at native resolution. Keep its pixels intact.
		if cfg.Width != appsdata.PhoneWidth*appsdata.PhoneScale || cfg.Height != appsdata.PhoneCardHeight*appsdata.PhoneScale || len(data) > appsdata.PreviewCardLimit {
			return nil, errors.New("invalid phone preview")
		}
		return data, nil
	}
	if cfg.Width != appsdata.PreviewWidth || cfg.Height != appsdata.PreviewHeight {
		return nil, errors.New("invalid desktop preview")
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var card bytes.Buffer
	if err := png.Encode(&card, dst); err != nil {
		return nil, err
	}
	if card.Len() > appsdata.PreviewCardLimit {
		return nil, errors.New("preview card too large")
	}
	return card.Bytes(), nil
}

func (s *Service) cached(ctx context.Context, id string, variant appsdata.PreviewVariant, key string) (appsdata.PreviewImage, error) {
	image, err := s.store.LoadAppPreview(ctx, id, variant)
	if errors.Is(err, recorderr.ErrNotFound) {
		return appsdata.PreviewImage{}, nil
	}
	if err != nil {
		return appsdata.PreviewImage{}, err
	}
	if image.Key != key {
		return appsdata.PreviewImage{}, nil
	}
	return image, nil
}

func (s *Service) source(ctx context.Context, id string, variant appsdata.PreviewVariant) (appsdata.PreviewSource, string, error) {
	source, err := s.store.AppPreviewSource(ctx, id)
	if err != nil {
		return source, "", err
	}
	source.Accent, err = s.accent(ctx)
	return source, appsdata.PreviewKey(source.Version, source.Accent, variant), err
}

// Key uses publication digests (which already bind the HTML) and the live
// state revision. The shared styles only need hashing once per build.
func (s *Service) Key(ctx context.Context, id string, variant appsdata.PreviewVariant) (string, error) {
	version, err := s.store.AppPreviewVersion(ctx, id)
	if err != nil {
		return "", err
	}
	accent, err := s.accent(ctx)
	if err != nil {
		return "", err
	}
	return appsdata.PreviewKey(version, accent, variant), nil
}

func (s *Service) accent(ctx context.Context) (string, error) {
	if settings, ok := s.store.(appsdata.Appearance); ok {
		avatar, err := settings.Avatar(ctx)
		return avatar.AppAccent(), err
	}
	return "", nil
}
