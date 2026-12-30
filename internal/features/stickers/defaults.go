package stickers

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

//go:embed defaults/manifest.json
var defaultManifest []byte

//go:embed defaults/*.gif
var defaultGIFs embed.FS

type defaultSticker struct {
	File, Title, Description string
}

func (s *Service) registerDefaults(ctx context.Context, hashes map[string]bool) {
	var items []defaultSticker
	if err := json.Unmarshal(defaultManifest, &items); err != nil {
		slog.WarnContext(ctx, "cannot load default sticker manifest", telemetry.FailureAt("stickers.manifest", err))
		return
	}
	// Keep the manifest order below existing uploads, even after a partial install.
	first := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, item := range items {
		if ctx.Err() != nil {
			return
		}
		if err := s.registerDefault(ctx, hashes, item, first.Add(-time.Duration(i)*time.Second)); err != nil {
			slog.WarnContext(ctx, "cannot register default sticker", telemetry.FailureAt("stickers.register", err))
		}
	}
}

func (s *Service) registerDefault(ctx context.Context, hashes map[string]bool, item defaultSticker, created time.Time) error {
	raw, err := defaultGIFs.ReadFile("defaults/" + item.File)
	if err != nil {
		return err
	}
	// Animated GIFs pass through prepare byte-for-byte. Skip decoding on restart.
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	active, known := hashes[hash]
	if known {
		if !active {
			return nil
		}
		if _, err := s.files.Stat(hash); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := validate(data.StickerChange{Title: &item.Title, Description: &item.Description}); err != nil {
		return err
	}
	p, err := prepare(raw, false)
	if err != nil {
		return err
	}
	if !p.Animated || p.MediaType != "image/gif" {
		return badImage
	}
	if err := s.write(p); err != nil || known {
		return err
	}
	p.ID, p.CreatedAt = record.NewID(), created
	p.Title, p.Description = item.Title, item.Description
	p.CreatedBy, p.Favorite = "assistant", true
	return s.store.InsertStickerIfAbsent(ctx, p.Record)
}
