package tools

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
)

const inaccessibleImage = tool.InputError("当前会话无法读取这张图片，请检查路径或附件 ID 后重试")

func (r *Tools) stickerPreview(ctx context.Context, id string) (media.ModelImage, error) {
	const missing = tool.InputError("找不到这张表情包，请重新查找。")
	if r.StickerImage == nil || !stickerdata.ValidID(id) {
		return media.ModelImage{}, missing
	}
	img, err := r.StickerImage(ctx, id)
	if errors.Is(err, stickerdata.ErrNotFound) {
		return media.ModelImage{}, missing
	}
	return img, err
}

// Only workspace/ addresses a disk image. Other relative names are session artifact keys.
func (r *Tools) ReadSessionImage(ctx context.Context, session, source string) (data []byte, workspaceSVG bool, err error) {
	if session == "" || source == "" || len(source) > 4096 {
		return nil, false, inaccessibleImage
	}
	if id, ok := strings.CutPrefix(source, "sticker:"); ok {
		img, err := r.stickerPreview(ctx, id)
		return img.Data, false, err
	}
	if r.WorkspaceFiles != nil && !strings.HasPrefix(source, "artifact:") {
		p, err := r.WorkspaceFiles.Paths().ModelPath(source)
		if err != nil {
			return nil, false, tool.InputError(err.Error())
		}
		if strings.HasPrefix(p, "workspace/") {
			file, _, err := r.WorkspaceFiles.OpenFile(p)
			if err != nil {
				return nil, false, inaccessibleImage
			}
			defer file.Close()
			body, err := io.ReadAll(io.LimitReader(file, media.MaxImageBytes+1))
			if err != nil {
				return nil, false, inaccessibleImage
			}
			return body, strings.HasSuffix(strings.ToLower(p), ".svg"), nil
		}
	}
	id, err := r.sessionArtifactID(ctx, session, source)
	store, ok := r.Store.(attachmentContentStore)
	if err != nil || !ok {
		return nil, false, inaccessibleImage
	}
	item, body, err := store.ArtifactContent(ctx, session, id, false)
	if err != nil || item.Status == artifactsdata.ArtifactDeleted || !strings.HasPrefix(item.MediaType, "image/") {
		return nil, false, inaccessibleImage
	}
	return body, false, nil
}

func (r *Tools) sessionArtifactID(ctx context.Context, session, source string) (string, error) {
	id, prefixed := strings.CutPrefix(source, "artifact:")
	if !artifactsdata.ValidUploadID("upl_" + id) {
		if prefixed || r.Artifacts == nil {
			return "", inaccessibleImage
		}
		path, err := validFilePath(source)
		if err != nil {
			return "", inaccessibleImage
		}
		id, err = r.Artifacts.ArtifactIDByPath(ctx, session, path)
		if err != nil {
			return "", inaccessibleImage
		}
	}
	return id, nil
}

func (r *Tools) ReferenceImage(ctx context.Context, session, source string) (media.ImageReference, error) {
	var data []byte
	var err error
	if source == "avatar:current" {
		if r.CurrentAvatar == nil {
			return media.ImageReference{}, inaccessibleImage
		}
		data, err = r.CurrentAvatar(ctx)
	} else {
		data, _, err = r.ReadSessionImage(ctx, session, source)
	}
	if err != nil {
		if e, ok := err.(tool.InputError); ok {
			return media.ImageReference{}, e
		}
		return media.ImageReference{}, inaccessibleImage
	}
	return artifacts.PrepareReference(data)
}
