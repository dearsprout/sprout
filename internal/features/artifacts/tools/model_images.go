package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// Allocate only on the request projection. The latest user message takes
// priority, then recent tool snapshots, then older user attachments.
func (r *Tools) ResolveModelImages(ctx context.Context, work workdata.Work, history []runagent.Item) ([]runagent.Item, error) {
	out := slices.Clone(history)
	budget := imageBudget{media.MaxContextImages, media.MaxContextImageBytes}
	current := -1
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Role == "user" {
			current = i
			break
		}
	}
	// An explicit video read must remain visible even if the user sent a
	// long clip that could otherwise fill every slot on each model step.
	priority := -1
	for i := len(history) - 1; i > current; i-- {
		if len(history[i].Images) > 0 && history[i].Images[0].Source == "video" {
			priority = i
			if err := r.resolveToolImages(ctx, work, history[i], &out[i], &budget, true); err != nil {
				return nil, err
			}
			break
		}
	}
	if current >= 0 {
		if err := r.resolveUserAttachments(ctx, work, &out[current], &budget, true); err != nil {
			return nil, err
		}
	}
	for i := len(history) - 1; i >= 0; i-- {
		message := history[i]
		if len(message.Images) == 0 || i == priority {
			continue
		}
		if err := r.resolveToolImages(ctx, work, message, &out[i], &budget, i > current); err != nil {
			return nil, err
		}
	}
	for i := current - 1; i >= 0; i-- {
		if out[i].Role == "user" {
			if err := r.resolveUserAttachments(ctx, work, &out[i], &budget, false); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (r *Tools) resolveToolImages(ctx context.Context, work workdata.Work, message runagent.Item, out *runagent.Item, budget *imageBudget, current bool) error {
	if message.Role != "tool" || message.ToolOutcome != toolresult.ToolCompleted {
		return errors.New("image context is unavailable for this task")
	}
	out.Images = nil
	omitted := false
	for _, ref := range message.Images {
		if ref.Source == "video" && (!current || !work.AcceptsImages(r.ModelImageInput)) {
			omitted = true
			continue
		}
		if ref.Source == "browser" && strings.TrimSpace(message.Text()) != "" && !work.BrowserVision() && !work.AcceptsImages(r.ModelImageInput) {
			continue
		}
		if ref.Bytes < 1 || ref.Bytes > media.MaxImageBytes {
			return errors.New("invalid image snapshot size")
		}
		if !budget.fits(ref.Bytes) {
			omitted = true
			continue
		}
		if r.WorkspaceFiles == nil {
			return errors.New("image context is unavailable for this task")
		}
		img, err := r.WorkspaceFiles.ResolveModelImage(ctx, work.SessionID, ref)
		if err != nil {
			return errors.New("saved image context is unavailable; read the image again")
		}
		budget.consume(img.Bytes)
		out.Images = append(out.Images, img)
	}
	if omitted {
		out.SetText(message.Text() + "\n[受图片数量或大小限制，本次省略较早的图片。需要时可重新读取。]")
	}
	return nil
}

type imageBudget struct{ count, size int }

func (b imageBudget) fits(n int) bool { return n > 0 && b.count > 0 && n <= b.size }
func (b *imageBudget) consume(n int)  { b.count--; b.size -= n }

type attachmentContentStore interface {
	ArtifactContent(context.Context, string, string, bool) (artifactsdata.Artifact, []byte, error)
}

func (r *Tools) resolveUserAttachments(ctx context.Context, work workdata.Work, message *runagent.Item, budget *imageBudget, current bool) error {
	if len(message.AttachmentRefs) == 0 {
		return nil
	}
	store, _ := r.Store.(attachmentContentStore)
	canSee := work.AcceptsImages(r.ModelImageInput) && store != nil
	var labels []string
	slots := videoSlots(work, message.AttachmentRefs, budget.count)
	for _, ref := range message.AttachmentRefs {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch {
		case ref.MediaType == stickerdata.PreviewType:
			label := fmt.Sprintf("[表情包 %s 暂无描述]", ref.ID)
			if work.AcceptsImages(r.ModelImageInput) && r.StickerImage != nil && budget.count > 0 {
				img, err := r.StickerImage(ctx, ref.ID)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err == nil && budget.fits(img.Bytes) {
					message.Images = append(message.Images, img)
					budget.consume(img.Bytes)
					label = fmt.Sprintf("[表情包 %s 暂无描述，已附静态图]", ref.ID)
				}
			}
			labels = append(labels, label)
		case strings.HasPrefix(ref.MediaType, "image/"):
			label := fmt.Sprintf("[图片：%q，ID %s，读取路径 artifact:%s]", ref.Name, ref.ID, ref.ID)
			if canSee && ref.Status == artifactsdata.ArtifactReady && budget.fits(ref.Size) {
				item, data, err := store.ArtifactContent(ctx, work.SessionID, ref.ID, false)
				if err == nil && item.Status == artifactsdata.ArtifactReady && item.MediaType == ref.MediaType {
					if reply := work.ReplyTo.Image(); reply != nil && reply.ArtifactID == ref.ID && len(reply.Points) > 0 {
						data, err = markImage(data, item.MediaType, reply.Points)
						if err != nil {
							return fmt.Errorf("mark referenced image: %w", err)
						}
					}
					img, _, err := media.PrepareModelImage(data)
					if err == nil && budget.fits(img.Bytes) {
						img.Source = "attachment"
						message.Images = append(message.Images, img)
						budget.consume(img.Bytes)
						label = fmt.Sprintf("[图片：%q，ID %s，已随消息提供图像输入]", ref.Name, ref.ID)
					}
				}
			}
			labels = append(labels, label)
		case strings.HasPrefix(ref.MediaType, "audio/"):
			labels = append(labels, artifactsdata.AudioLabel(ref))
		case ref.MediaType == artifactsdata.VideoMediaType:
			if current {
				labels = append(labels, r.attachVideo(ctx, work, ref, slots[ref.ID], budget, &message.Images))
				if ctx.Err() != nil {
					return ctx.Err()
				}
			} else {
				labels = append(labels, "["+videoLabel(ref)+"]")
			}
		default:
			labels = append(labels, fmt.Sprintf("[文件：%q，ID %s，读取路径 artifact:%s]", ref.Name, ref.ID, ref.ID))
		}
	}
	if message.Text() != "" {
		message.SetText(message.Text() + "\n\n")
	}
	description := strings.Join(labels, "\n")
	message.SetText(message.Text() + description)
	message.QuotedData = append(slices.Clone(message.QuotedData), description)
	return nil
}

func (r *Tools) readMessageArtifact(ctx context.Context, work workdata.Work, id string, offset, limit int64, args rttool.Arguments) (workspacefs.ModelRead, error) {
	store, ok := r.Store.(attachmentContentStore)
	if !ok || !artifactsdata.ValidUploadID("upl_"+id) || offset < 1 || limit < 1 || limit > 10000 {
		return workspacefs.ModelRead{}, workspacefs.ErrInvalid
	}
	if videos, ok := r.Store.(videoStore); ok {
		stream, err := videos.ArtifactStream(ctx, work.SessionID, id)
		if err == nil {
			if stream.Status == artifactsdata.ArtifactDeleted {
				return workspacefs.ModelRead{}, fs.ErrNotExist
			}
			if strings.HasPrefix(stream.MediaType, "audio/") {
				if args.Has("times") || args.Has("range") {
					return workspacefs.ModelRead{}, rttool.InputError("时间参数仅用于会话视频")
				}
				return workspacefs.ModelRead{Text: artifactsdata.AudioLabel(stream.Artifact)}, nil
			}
			if args.Has("offset") || args.Has("limit") {
				return workspacefs.ModelRead{}, rttool.InputError("视频请用 times 或 range 指定秒数")
			}
			var times, span []float64
			if args.Has("times") {
				_ = json.Unmarshal(args["times"], &times)
			}
			if args.Has("range") {
				_ = json.Unmarshal(args["range"], &span)
			}
			return r.readVideo(ctx, work, stream, times, span)
		}
		if !errors.Is(err, recorderr.ErrNotFound) {
			return workspacefs.ModelRead{}, err
		}
	}
	if args.Has("times") || args.Has("range") {
		return workspacefs.ModelRead{}, rttool.InputError("时间参数仅用于会话视频")
	}
	item, data, err := store.ArtifactContent(ctx, work.SessionID, id, false)
	if errors.Is(err, recorderr.ErrNotFound) || (err == nil && item.Status == artifactsdata.ArtifactDeleted) {
		return workspacefs.ModelRead{}, fs.ErrNotExist
	}
	if err != nil {
		return workspacefs.ModelRead{}, err
	}
	switch {
	case strings.HasPrefix(item.MediaType, "text/"):
		text, err := workspacefs.ModelLines(data, offset, limit)
		return workspacefs.ModelRead{Text: text}, err
	case strings.HasPrefix(item.MediaType, "image/"):
		if offset != 1 {
			return workspacefs.ModelRead{}, workspacefs.ErrInvalid
		}
		if !work.AcceptsImages(r.ModelImageInput) {
			return workspacefs.ModelRead{}, rttool.InputError("the selected model does not accept image input")
		}
		img, _, err := media.PrepareModelImage(data)
		if err != nil {
			return workspacefs.ModelRead{}, workspacefs.ErrUnsupported
		}
		ref, err := r.WorkspaceFiles.SaveModelImage(ctx, work.SessionID, img)
		if err != nil {
			return workspacefs.ModelRead{}, err
		}
		return workspacefs.ModelRead{
			Text: fmt.Sprintf("读取图像 %q（%d × %d，读取路径 artifact:%s）", item.Name, img.Width, img.Height, item.ID), Images: []media.ModelImage{ref},
		}, nil
	case documentcontract.Candidate(item.Name, data) && !r.WorkspaceFiles.HasDocumentReader():
		return workspacefs.ModelRead{}, documentcontract.ErrNotIncluded
	default:
		return workspacefs.ModelRead{}, workspacefs.ErrUnsupported
	}
}
