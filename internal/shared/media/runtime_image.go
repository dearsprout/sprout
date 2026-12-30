package media

import (
	"context"
	"time"
)

// RuntimeImage marks a reference-capable, single-attempt image route.
const RuntimeImage = "runtime"

// RuntimeImageError exposes only fixed categories and a service-provided
// reset. It must never contain a path, a provider message or model output.
type RuntimeImageError struct {
	Kind  string
	Reset time.Time
}

func (e *RuntimeImageError) QuotaReset() time.Time { return e.Reset }
func (e *RuntimeImageError) Unwrap() error {
	switch e.Kind {
	case "not_installed", "not_logged_in", "unsupported", "probe_failed":
		return ErrImageUnavailable
	case "quota":
		return ErrImageQuota
	case "timeout":
		return ErrImageTimeout
	case "canceled":
		return context.Canceled
	}
	return ErrImageFailed
}
func (e *RuntimeImageError) Error() string {
	switch e.Kind {
	case "not_installed":
		return "找不到图像生成运行时，请检查安装和程序路径。"
	case "not_logged_in":
		return "图像生成运行时尚未登录，请先登录。"
	case "unsupported":
		return "当前运行时或账号不支持生图，请更换账号或图片服务。"
	case "probe_failed":
		return "无法确认运行时的生图能力，请检查运行时。"
	case "quota":
		if !e.Reset.IsZero() {
			return "图片生成额度已用尽，预计 " + e.Reset.Local().Format("2006-01-02 15:04:05 MST") + " 恢复。"
		}
		return ErrImageQuota.Error()
	case "timeout":
		return "图片生成超时，结果未知，请勿自动重试。"
	case "canceled":
		return "图片生成已取消。"
	case "file_id":
		return "运行时只返回了图片编号，无法取得图片，请勿自动重试。"
	case "no_image":
		return "运行时未返回图片，请勿自动重试。"
	case "invalid":
		return "运行时返回的图片无效，请勿自动重试。"
	}
	return "运行时生图失败，请勿自动重试。"
}
