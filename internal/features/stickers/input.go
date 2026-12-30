package stickers

import (
	"context"
	"time"

	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

// WaitForDescriptions shares one deadline across all the stickers in an input.
// Time spent queued behind another input counts towards the same bound.
func WaitForDescriptions(ctx context.Context, store any, ids []string, accepted time.Time) error {
	reader, ok := store.(interface {
		PendingStickers(context.Context, []string) (<-chan struct{}, error)
	})
	if !ok || len(ids) == 0 {
		return nil
	}
	const limit = 10 * time.Second
	budget := limit
	if !accepted.IsZero() {
		budget = min(limit, time.Until(accepted.Add(limit)))
	}
	wait, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	for wait.Err() == nil {
		changed, err := reader.PendingStickers(wait, ids)
		if wait.Err() != nil {
			break
		}
		if err != nil || changed == nil {
			return err
		}
		select {
		case <-changed:
		case <-wait.Done():
		}
	}
	return ctx.Err()
}

func (s *Service) preview(v data.Record) ([]byte, error) {
	raw, err := s.read(v.SHA256)
	if err != nil || !v.Animated {
		return raw, err
	}
	p, err := prepare(raw, false)
	return p.preview, err
}

// ModelImage hydrates a verified reference only for the model request.
func (s *Service) ModelImage(ctx context.Context, id string) (media.ModelImage, error) {
	v, err := s.store.ActiveSticker(ctx, id)
	if err != nil {
		return media.ModelImage{}, err
	}
	b, err := s.preview(v)
	if err != nil {
		return media.ModelImage{}, err
	}
	img, _, err := media.PrepareModelImage(b)
	img.Source = "sticker"
	return img, err
}
