package tools

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type SpeechGenerator interface {
	GenerateSpeech(ctx context.Context, text, voice string) ([]byte, error)
}

func (r *Tools) RegisterSpeech() {
	if r.Artifacts == nil {
		return
	}
	entry := assistantdata.MakeEntry(artifactsdata.GenerateSpeech, "tools/media-generate-speech", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, 3*time.Minute, tooldata.Show(tooldata.Plain, "生成朗读", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("text"), rttool.Optional("voice"), {Name: "present_now", Kind: "boolean"}}, r.generateSpeech)
	entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
	r.Entries.Set(artifactsdata.GenerateSpeech, entry)
}

func (r *Tools) generateSpeech(ctx context.Context, w assistantdata.Invocation, args rttool.Arguments) (any, error) {
	text, voice := strings.TrimSpace(args.Text("text")), strings.TrimSpace(args.Text("voice"))
	if text == "" || utf8.RuneCountInString(text) > 400 {
		return nil, rttool.InputError("请提供朗读正文，每次最多 400 字，长文请分段生成")
	}
	key := w.EffectID()
	signature := artifactSignature(artifactsdata.GenerateSpeech, text, voice, strconv.FormatBool(presentNow(args)))
	item, err := r.Artifacts.ArtifactWriteResult(ctx, w.Work, key, signature)
	if errors.Is(err, record.ErrNotFound) {
		if r.Speech == nil {
			return nil, rttool.InputError(media.ErrSpeechUnavailable.Error())
		}
		var body []byte
		body, err = r.Speech.GenerateSpeech(ctx, text, voice)
		switch {
		case errors.Is(err, media.ErrSpeechUnavailable):
			return nil, rttool.InputError(media.ErrSpeechUnavailable.Error())
		case errors.Is(err, quota.ErrPaused):
			return nil, err
		case quota.IsExhausted(err):
			return nil, rttool.InputError("语音合成额度不足，请等额度恢复后重试")
		case err != nil:
			return nil, rttool.InputError("朗读生成失败，请检查音色或稍后重试")
		}
		kind, _ := media.InspectAudio(body)
		ext := map[string]string{"audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/wav": ".wav"}[kind]
		if ext == "" {
			return nil, rttool.InputError("语音合成服务没有返回可播放的音频，请检查语音合成配置")
		}
		item, err = r.Artifacts.WriteArtifact(ctx, w.Work, artifactsdata.ArtifactWrite{
			Key: key, Signature: signature, Path: path.Join("speech", key, "朗读"+ext), MediaType: kind, Content: body, Exclusive: true, File: true, PresentNow: presentNow(args),
		})
	}
	if err != nil {
		return nil, err
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		return nil, rttool.InputError("这段朗读已删除，请重新生成")
	}
	return artifactsdata.Result(item), nil
}
