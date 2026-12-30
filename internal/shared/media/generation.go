package media

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	MaxContextImages       = 8
	MaxContextImageBytes   = 24 << 20
	MaxGeneratedImageBytes = 8 << 20
	VideoTimeout           = 10 * time.Minute
)

type ImageRequest struct {
	Prompt, Format, Key string
	References          []ImageReference
}

// OriginalSHA256 identifies the source even when Data has been resized.
type ImageReference struct {
	MediaType, OriginalSHA256 string
	Data                      []byte `json:"-"`
}

var (
	ErrSpeechUnavailable = errors.New("请先在模型设置中配置语音合成岗位和音色，再生成朗读")
	ErrImageUnavailable  = errors.New("图片生成未配置，请配置后重试")
	ErrImageReferences   = errors.New("当前图片协议不支持参考图，请切换协议或去掉参考图后重试")
	ErrImageLimited      = errors.New("图片生成已限流，请稍后重试")
	ErrImageQuota        = errors.New("图片生成额度不足，请等额度恢复后重试")
	ErrImageRejected     = errors.New("图片内容被拒，请修改提示词或参考图后重试")
	ErrImageTimeout      = errors.New("图片生成超时，请稍后重试")
	ErrImageFailed       = errors.New("图片生成失败，请稍后重试")
)

// ImageFailure carries only a fixed category, HTTP status and a public error.
// Never retain the provider response, transport error or signed URL.
type ImageFailure struct {
	Kind   string
	Status int
	Public error
}

func (e *ImageFailure) HTTPStatus() int { return e.Status }
func (e *ImageFailure) Error() string   { return e.Public.Error() }
func (e *ImageFailure) Unwrap() error   { return e.Public }

func ImageFailed(kind string) error {
	return &ImageFailure{Kind: kind, Public: ErrImageFailed}
}

func RetryImage(err error) bool {
	switch ImageGenerationError(err) {
	case ErrImageTimeout:
		return true
	case ErrImageFailed:
		var failure *ImageFailure
		if !errors.As(err, &failure) {
			return true
		}
		switch failure.Kind {
		case "submit", "download", "decode", "no_image":
			return true
		case "submit_http", "download_http":
			return failure.Status/100 == 5 || failure.Kind == "download_http" && (failure.Status == 401 || failure.Status == 403 || failure.Status == 404)
		}
	}
	return false
}

// ImageGenerationError recognizes only stable public errors, even when wrapped.
func ImageGenerationError(err error) error {
	var runtimeErr *RuntimeImageError
	if errors.As(err, &runtimeErr) {
		return runtimeErr
	}
	for _, safe := range []error{ErrImageUnavailable, ErrImageReferences, ErrImageLimited, ErrImageQuota, ErrImageRejected, ErrImageTimeout, ErrImageFailed} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return nil
}

type VideoRequest struct {
	Prompt, Key, Ratio, TaskID string
	Duration                   int
	References                 []ImageReference
	Submitted                  func(context.Context, string) error
}
type VideoError string

func (e VideoError) Error() string { return string(e) }

const (
	ErrVideoUnavailable VideoError = "视频生成未配置，请先选择视频模型"
	ErrVideoLimited     VideoError = "视频生成已限流，请稍后重试"
	ErrVideoQuota       VideoError = "视频生成额度不足，请等额度恢复后重试"
	ErrVideoRejected    VideoError = "视频内容被拒，请修改提示词或参考图"
	ErrVideoTimeout     VideoError = "视频生成超时，请稍后重试"
	ErrVideoFailed      VideoError = "视频生成失败，请稍后重试"
)

// ErrVideoInvalid distinguishes an unusable completed clip from a failed
// inference, while keeping the same public error for ordinary video tools.
var ErrVideoInvalid = fmt.Errorf("invalid output: %w", ErrVideoFailed)

type GeneratedVideo struct{ Content, Thumbnail []byte }

// VideoProfile describes the configured adapter's actual image input. An
// empty mode means unavailable. Never persist endpoints or credentials here.
type VideoProfile struct {
	Provider, Model, Mode string
}

const (
	VideoText      = "text"
	VideoFirst     = "first_frame"
	VideoEnds      = "first_last"
	VideoReference = "reference_image"
)
