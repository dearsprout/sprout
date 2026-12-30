package api

import (
	"context"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
)

type Content struct {
	MediaType, SHA256 string
	Bytes             []byte
}

type Library interface {
	List(context.Context) ([]data.Sticker, error)
	Add(context.Context, []byte, *data.StickerSource) (data.Sticker, bool, error)
	Update(context.Context, string, data.StickerChange) (data.Sticker, error)
	Delete(context.Context, string) error
	Content(context.Context, string) (Content, error)
}
