package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strconv"
	"strings"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type VideoGenerator interface {
	VideoAvailable(context.Context) bool
	GenerateVideo(context.Context, media.VideoRequest) (media.GeneratedVideo, error)
}

func (r *Tools) RegisterVideoGeneration() {
	r.Add(artifactsdata.GenerateArtifactVideo, "tools/media-generate-video", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, media.VideoTimeout, tooldata.Show(tooldata.Plain, "使用工具 media.generate_video", tooldata.Generic, "creating_video")).Needs(tooldata.Video),
		[]rttool.Field{rttool.Required("path"), rttool.Required("prompt"), rttool.Optional("ratio"), {Name: "present_now", Kind: "boolean"},
			{Name: "duration", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 2, "maximum": 15}},
			{Name: "reference_images", Kind: "string_array", Schema: map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": 2}}}, r.generateArtifactVideo)
}

func (r *Tools) generateArtifactVideo(ctx context.Context, w assistantdata.Invocation, args rttool.Arguments) (any, error) {
	if r.Videos == nil {
		return nil, rttool.InputError(media.ErrVideoUnavailable.Error())
	}
	filename, err := deliveryPath(args.Text("path"))
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(path.Ext(filename), ".mp4") {
		return nil, rttool.InputError("use a relative .mp4 workspace path")
	}
	prompt := strings.TrimSpace(args.Text("prompt"))
	if prompt == "" || len(prompt) > 4096 || strings.ContainsRune(prompt, 0) {
		return nil, rttool.InputError("invalid video prompt")
	}

	key := w.EffectID()
	in := media.VideoRequest{Prompt: prompt, Key: key, Ratio: args.Text("ratio"), Duration: int(args.Integer("duration"))}
	if args.Has("duration") && (in.Duration < 2 || in.Duration > 15) {
		return nil, rttool.InputError("视频时长须为 2 至 15 秒")
	}
	parts := []string{artifactsdata.GenerateArtifactVideo, filename, prompt, in.Ratio, strconv.Itoa(in.Duration), strconv.FormatBool(presentNow(args))}
	if args.Has("reference_images") {
		var sources []string
		if json.Unmarshal(args["reference_images"], &sources) != nil || len(sources) == 0 || len(sources) > 2 {
			return nil, rttool.InputError("请提供一至两张图片")
		}
		for _, source := range sources {
			ref, err := r.ReferenceImage(ctx, w.SessionID, source)
			if err != nil {
				return nil, err
			}
			in.References = append(in.References, ref)
			parts = append(parts, ref.OriginalSHA256)
		}
	}
	signature := artifactSignature(parts...)
	if store, ok := r.Store.(videoTasks); ok {
		path, sig, id, err := store.VideoTask(ctx, w.Work, key)
		if err != nil {
			return nil, err
		}
		if id != "" && (path != filename || signature != sig) {
			return nil, recorderr.ErrConflict
		}
		in.TaskID = id
		in.Submitted = func(ctx context.Context, id string) error {
			return store.SaveVideoTask(ctx, w.Work, key, filename, signature, id)
		}
	}
	return r.finishVideo(ctx, w, filename, signature, in, presentNow(args))
}

type videoTasks interface {
	VideoTask(context.Context, workdata.Work, string) (string, string, string, error)
	SaveVideoTask(context.Context, workdata.Work, string, string, string, string) error
}

// Recovery can poll a recorded task, but can never issue a new POST.
func (r *Tools) recoverVideo(ctx context.Context, w assistantdata.Invocation, present bool) (string, bool, error) {
	store, ok := r.Store.(videoTasks)
	if !ok || r.Videos == nil {
		return "", false, nil
	}
	path, sig, id, err := store.VideoTask(ctx, w.Work, w.EffectID())
	if err != nil || id == "" {
		return "", false, err
	}
	item, err := r.finishVideo(ctx, w, path, sig, media.VideoRequest{TaskID: id, Key: w.EffectID()}, present)
	if err != nil {
		return "", false, err
	}
	b, err := json.Marshal(item)
	return string(b), true, err
}

func (r *Tools) finishVideo(ctx context.Context, w assistantdata.Invocation, filename, signature string, in media.VideoRequest, present bool) (artifactsdata.Generated, error) {
	key := in.Key
	item, err := r.Artifacts.ArtifactWriteResult(ctx, w.Work, key, signature)
	if err == nil {
		return generatedVideoResult(item)
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return artifactsdata.Generated{}, err
	}
	if err := r.checkDelivery(ctx, w.SessionID, filename); err != nil {
		return artifactsdata.Generated{}, err
	}
	output, err := r.Videos.GenerateVideo(ctx, in)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return artifactsdata.Generated{}, err
		}
		var safe media.VideoError
		if errors.Is(err, context.DeadlineExceeded) {
			safe = media.ErrVideoTimeout
		} else if !errors.As(err, &safe) {
			safe = media.ErrVideoFailed
		}
		return artifactsdata.Generated{}, rttool.InputError(safe.Error())
	}
	if media.ValidateVideo(output.Content) != nil || media.ValidateThumbnail(output.Thumbnail) != nil {
		return artifactsdata.Generated{}, rttool.InputError("视频或封面格式无效")
	}
	item, err = r.deliver(ctx, w.Work, artifactsdata.ArtifactWrite{
		Key: key, Signature: signature, Path: filename, MediaType: artifactsdata.VideoMediaType,
		Content: output.Content, Thumbnail: output.Thumbnail, Exclusive: true, PresentNow: present,
	})
	if err != nil {
		return artifactsdata.Generated{}, err
	}
	return generatedVideoResult(item)
}

func generatedVideoResult(item artifactsdata.Artifact) (artifactsdata.Generated, error) {
	if item.Status == artifactsdata.ArtifactDeleted {
		return artifactsdata.Generated{}, rttool.InputError("the video produced by this action was deleted")
	}
	return artifactsdata.GeneratedResult(item), nil
}
