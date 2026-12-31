package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type ImageGenerator interface {
	ImageProtocol(context.Context) string
	GenerateImage(context.Context, media.ImageRequest) ([]byte, error)
}

const maxParallelImages = 4

func (r *Tools) RegisterImageGeneration() {
	r.imageSlots = make(chan struct{}, maxParallelImages)
	entry := assistantdata.MakeEntry(artifactsdata.GenerateArtifactImage, "tools/media-generate-image", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, 3*time.Minute, tooldata.Show(tooldata.Plain, "生成图片", tooldata.Generic, "creating_image")).Needs(tooldata.Image), []rttool.Field{
		rttool.Required("path"), {Name: "present_now", Kind: "boolean"},
		{Name: "prompt", Kind: "string", Required: true, Schema: map[string]any{"type": "string", "maxLength": 8000}},
		{Name: "reference_images", Kind: "string_array", Schema: map[string]any{"type": "array", "items": map[string]any{"type": "string", "minLength": 1}, "minItems": 1, "maxItems": 3}},
	}, r.generateArtifactImage)
	entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
	entry.BatchSize = imageBatchSize
	r.Entries.Set(artifactsdata.GenerateArtifactImage, entry)
}

// Stop before a repeated output or a dependency on an earlier output.
func imageBatchSize(calls []llm.ToolCall) int {
	paths, inputs := map[string]bool{}, map[string]bool{}
	for i, call := range calls[:min(len(calls), maxParallelImages)] {
		var args struct {
			Path       string   `json:"path"`
			References []string `json:"reference_images"`
		}
		if json.Unmarshal([]byte(call.Arguments), &args) != nil {
			return i
		}
		output, err := deliveryPath(args.Path)
		if err != nil || paths[output] || inputs[output] {
			return i
		}
		for _, ref := range args.References {
			if p, err := deliveryPath(ref); err == nil {
				ref = p
			}
			if paths[ref] {
				return i
			}
			inputs[ref] = true
		}
		paths[output] = true
	}
	return len(paths)
}

func (r *Tools) generateArtifactImage(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
	if r.Images == nil || r.Artifacts == nil || r.Images.ImageProtocol(ctx) == "" {
		return nil, media.ErrImageUnavailable
	}
	filename, err := deliveryPath(a.Text("path"))
	if err != nil {
		return nil, err
	}
	var format string
	switch strings.ToLower(path.Ext(filename)) {
	case ".png":
		format = "png"
	case ".jpg", ".jpeg":
		format = "jpeg"
	default:
		return nil, rttool.InputError("请使用 .png、.jpg 或 .jpeg 相对路径重试")
	}
	prompt := a.Text("prompt")
	if len(prompt) > 8000 || strings.ContainsRune(prompt, 0) {
		return nil, rttool.InputError("请将提示词控制在 8000 字节以内，去除空字符后重试")
	}
	var sources []string
	if a.Has("reference_images") {
		if json.Unmarshal(a["reference_images"], &sources) != nil || len(sources) < 1 || len(sources) > 3 {
			return nil, rttool.InputError("请提供 1 至 3 张参考图后重试")
		}
		if r.Images.ImageProtocol(ctx) == "image_generation" {
			return nil, media.ErrImageReferences
		}
	}
	parts := []string{artifactsdata.GenerateArtifactImage, filename, prompt, strconv.FormatBool(presentNow(a))}
	var references []media.ImageReference
	for _, source := range sources {
		ref, err := r.ReferenceImage(ctx, w.SessionID, source)
		if err != nil {
			return nil, err
		}
		references = append(references, ref)
		parts = append(parts, ref.OriginalSHA256)
	}
	key := w.EffectID()
	signature := artifactSignature(parts...)
	saved, err := r.Artifacts.ArtifactWriteResult(ctx, w.Work, key, signature)
	if err == nil {
		return generatedImageResult(saved)
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return nil, err
	}
	if err := r.checkDelivery(ctx, w.SessionID, filename); err != nil {
		return nil, err
	}
	body, err := r.GenerateImage(ctx, media.ImageRequest{Prompt: prompt, Format: format, Key: artifactSignature(key, signature), References: references})
	if err != nil {
		return nil, err
	}
	thumbnail, err := artifacts.ImageThumbnail(body, format)
	if err != nil {
		return nil, err
	}
	item, err := r.deliver(ctx, w.Work, artifactsdata.ArtifactWrite{
		Key: key, Signature: signature, Path: filename, MediaType: "image/" + format, Content: body,
		Thumbnail: thumbnail, Exclusive: true, PresentNow: presentNow(a),
	})
	if err != nil {
		return nil, err
	}
	return generatedImageResult(item)
}

func (r *Tools) DraftPreview(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
	store, ok := r.Store.(interface {
		DraftFrame(context.Context, string, string, int) (media.ModelImage, error)
	})
	if !ok || !w.InteractiveChat() || r.Artifacts == nil || r.WorkspaceFiles == nil {
		return nil, rttool.InputError("当前无法发送草稿截图")
	}
	id := a.Text("build_id")
	frame := 1
	if a.Has("frame") {
		frame = int(a.Integer("frame"))
	}
	key := w.EffectID()
	signature := artifactSignature("app.preview", id, strconv.Itoa(frame))
	saved, err := r.Artifacts.ArtifactWriteResult(ctx, w.Work, key, signature)
	if err == nil {
		return generatedImageResult(saved)
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return nil, err
	}
	ref, err := store.DraftFrame(ctx, w.SessionID, id, frame-1)
	if errors.Is(err, recorderr.ErrNotFound) {
		return nil, rttool.InputError("本会话该草稿没有对应的有效检查截图，不能预览")
	}
	if err != nil {
		return nil, err
	}
	img, err := r.WorkspaceFiles.ResolveModelImage(ctx, w.SessionID, ref)
	if err != nil {
		return nil, err
	}
	if img.MediaType != "image/png" {
		return nil, rttool.InputError("检查截图格式不可用")
	}
	filename, err := deliveryPath("草稿预览-" + key + ".png")
	if err != nil {
		return nil, err
	}
	if err = r.checkDelivery(ctx, w.SessionID, filename); err != nil {
		return nil, err
	}
	thumb, err := artifacts.ImageThumbnail(img.Data, "png")
	if err != nil {
		return nil, err
	}
	item, err := r.deliver(ctx, w.Work, artifactsdata.ArtifactWrite{Key: key, Signature: signature, Path: filename, MediaType: img.MediaType, Content: img.Data, Thumbnail: thumb, Exclusive: true, PresentNow: true})
	if err != nil {
		return nil, err
	}
	return generatedImageResult(item)
}

func generatedImageResult(item artifactsdata.Artifact) (artifactsdata.Generated, error) {
	if item.Status == artifactsdata.ArtifactDeleted {
		return artifactsdata.Generated{}, rttool.InputError("这次生成的图片已删除，请换新路径重试")
	}
	return artifactsdata.GeneratedResult(item), nil
}

func (r *Tools) ImageProtocol(ctx context.Context) string {
	if r.Images == nil {
		return ""
	}
	return r.Images.ImageProtocol(ctx)
}

// All foreground and background image calls share the same instance limit.
func (r *Tools) GenerateImage(ctx context.Context, request media.ImageRequest) ([]byte, error) {
	if r.Images == nil {
		return nil, media.ErrImageUnavailable
	}
	select {
	case r.imageSlots <- struct{}{}:
		defer func() { <-r.imageSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	body, err := r.Images.GenerateImage(ctx, request)
	if err == nil {
		return body, nil
	}
	if errors.Is(err, quota.ErrPaused) {
		return nil, err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, media.ErrImageTimeout
	}
	var failure *media.ImageFailure
	if errors.As(err, &failure) && media.ImageGenerationError(failure.Public) != nil {
		return nil, failure
	}
	if safe := media.ImageGenerationError(err); safe != nil {
		return nil, safe
	}
	return nil, media.ErrImageFailed
}
