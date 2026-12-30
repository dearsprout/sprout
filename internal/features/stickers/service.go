package stickers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	api "github.com/dearsprout/sprout/internal/features/stickers/api"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Store interface {
	Stickers(context.Context) ([]data.Sticker, error)
	StickerHashes(context.Context) (map[string]bool, error)
	InsertStickerIfAbsent(context.Context, data.Record) error
	ActiveSticker(context.Context, string) (data.Record, error)
	StickerContent(context.Context, string) (data.Record, error)
	StickerByHash(context.Context, string) (data.Record, error)
	SaveSticker(context.Context, data.Record, *data.StickerSource, *workdata.Work) (data.Sticker, bool, error)
	ChangeSticker(context.Context, string, data.StickerChange, *workdata.Work) (data.Sticker, error)
	DeleteSticker(context.Context, string, *workdata.Work) error
	NextSticker(context.Context) (data.Record, error)
	DescribeSticker(context.Context, data.Record, string, string, time.Time) error
	SendSticker(context.Context, workdata.Work, string) error
	ArtifactContent(context.Context, string, string, bool) (artifacts.Artifact, []byte, error)
}

type Observer func(context.Context, bool, observation.Task) (string, error)
type Renderer interface {
	RenderSVG(context.Context, []byte) ([]byte, error)
}
type Service struct {
	store    Store
	files    *os.Root
	observe  Observer
	renderer Renderer
	wake     chan struct{}
}

func New(ctx context.Context, home string, store Store, observe Observer, renderer Renderer) (*Service, error) {
	root, err := openLibrary(home)
	if err != nil {
		return nil, err
	}
	s := &Service{store: store, files: root, observe: observe, renderer: renderer, wake: make(chan struct{}, 1)}
	if err := s.initialize(ctx); err != nil {
		root.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error { return s.files.Close() }

func (s *Service) List(ctx context.Context) ([]data.Sticker, error) { return s.store.Stickers(ctx) }

func (s *Service) Content(ctx context.Context, id string) (api.Content, error) {
	r, err := s.store.StickerContent(ctx, id)
	if err != nil {
		return api.Content{}, err
	}
	b, err := s.read(r.SHA256)
	return api.Content{Bytes: b, MediaType: r.MediaType, SHA256: r.SHA256}, err
}

func (s *Service) Source(ctx context.Context, id string) ([]byte, error) {
	v, err := s.store.ActiveSticker(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.read(v.SHA256)
}

func (s *Service) Add(ctx context.Context, raw []byte, src *data.StickerSource) (data.Sticker, bool, error) {
	if src != nil {
		item, b, err := s.store.ArtifactContent(ctx, src.SessionID, src.ArtifactID, false)
		if err != nil {
			return data.Sticker{}, false, err
		}
		if item.Status == artifacts.ArtifactDeleted {
			return data.Sticker{}, false, record.ErrNotFound
		}
		if !strings.HasPrefix(item.MediaType, "image/") {
			return data.Sticker{}, false, badImage
		}
		raw = b
	}
	p, err := prepare(raw, false)
	if err != nil {
		return data.Sticker{}, false, err
	}
	p.Title, p.CreatedBy, p.Favorite, p.Describing = "表情包", "user", true, true
	return s.save(ctx, p, src, nil)
}

func (s *Service) save(ctx context.Context, p picture, src *data.StickerSource, w *workdata.Work) (data.Sticker, bool, error) {
	p.ID = record.NewID()
	if err := s.write(p); err != nil {
		return data.Sticker{}, false, err
	}
	item, created, err := s.store.SaveSticker(ctx, p.Record, src, w)
	if err == nil && item.Describing {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return item, created, err
}

func validate(p data.StickerChange) error {
	if p.Title == nil && p.Description == nil && p.Favorite == nil {
		return record.ErrInvalid
	}
	check := func(v *string, lo, hi int) bool {
		if v == nil {
			return true
		}
		*v = strings.TrimSpace(*v)
		n := utf8.RuneCountInString(*v)
		return n >= lo && n <= hi && !strings.ContainsFunc(*v, unicode.IsControl) && !strings.Contains(strings.ToLower(*v), "[[sticker:")
	}
	if !check(p.Title, 2, 8) || !check(p.Description, 1, 80) {
		return fmt.Errorf("%w: 标题限 2–8 个字，描述限 1–80 个字", record.ErrInvalid)
	}
	return nil
}

func (s *Service) Update(ctx context.Context, id string, p data.StickerChange) (data.Sticker, error) {
	return s.Edit(ctx, id, p, nil)
}

func (s *Service) Edit(ctx context.Context, id string, p data.StickerChange, w *workdata.Work) (data.Sticker, error) {
	if err := validate(p); err != nil {
		return data.Sticker{}, err
	}
	return s.store.ChangeSticker(ctx, id, p, w)
}

func (s *Service) Delete(ctx context.Context, id string) error {
	return s.store.DeleteSticker(ctx, id, nil)
}

func (s *Service) Remove(ctx context.Context, w workdata.Work, id string) error {
	return s.store.DeleteSticker(ctx, id, &w)
}

func (s *Service) Send(ctx context.Context, w workdata.Work, id string) error {
	return s.store.SendSticker(ctx, w, id)
}

func (s *Service) Create(ctx context.Context, w workdata.Work, raw []byte, svg, remove bool, title, description string) (data.Sticker, string, error) {
	if !w.InteractiveChat() {
		return data.Sticker{}, "", record.ErrInvalid
	}
	if svg {
		if len(raw) > data.MaxInput || s.renderer == nil {
			return data.Sticker{}, "", fmt.Errorf("%w: SVG 渲染不可用或文件过大", record.ErrInvalid)
		}
		var err error
		raw, err = s.renderer.RenderSVG(ctx, raw)
		var startup *browsercontract.StartupError
		if errors.As(err, &startup) {
			return data.Sticker{}, "", startup
		}
		if err != nil {
			return data.Sticker{}, "", fmt.Errorf("%w: 无法渲染 SVG，请使用独立的静态 SVG 和内嵌文字", record.ErrInvalid)
		}
	}
	p, err := prepare(raw, remove)
	if err != nil {
		return data.Sticker{}, "", err
	}
	p.CreatedBy = "assistant"
	p.Title, p.Description = strings.TrimSpace(title), strings.TrimSpace(description)
	if p.Title == "" || p.Description == "" {
		prior, err := s.store.StickerByHash(ctx, p.SHA256)
		if err != nil && !errors.Is(err, data.ErrNotFound) {
			return data.Sticker{}, "", err
		}
		if err == nil && !prior.Describing {
			p.Title, p.Description = prior.Title, prior.Description
		} else {
			t, d, e := s.describe(ctx, p.preview)
			if e != nil {
				if ctx.Err() != nil {
					return data.Sticker{}, "", ctx.Err()
				}
				p.note += "未能识别图片，可以稍后修改标题和描述。"
				t = "表情包"
			}
			if p.Title == "" {
				p.Title = t
			}
			if p.Description == "" {
				p.Description = d
			}
		}
	}
	change := data.StickerChange{Title: &p.Title}
	if p.Description != "" {
		change.Description = &p.Description
	}
	if err := validate(change); err != nil {
		return data.Sticker{}, "", err
	}
	item, _, err := s.save(ctx, p, nil, &w)
	return item, p.note, err
}
