package contract

import (
	"context"
	"fmt"
	"strings"
)

// AuditSample is an ephemeral input for the two additional phone frames.
// A dynamic page gets a separate read-only query, a static page a classic script.
type AuditSample struct {
	Query  PreviewQuery
	Script string
}

type Frame struct {
	State           string   `json:"state"`
	Width           int      `json:"width"`
	Height          int      `json:"height"`
	Theme           string   `json:"theme"`
	PNG             []byte   `json:"-"`
	Errors          []string `json:"script_errors"`
	Overflow        int      `json:"horizontal_overflow"`
	Small           []string `json:"small_targets"`
	Contrast        []string `json:"low_contrast"`
	Obscured        []string `json:"obscured_by_bars"`
	Blank           bool     `json:"blank"`
	Settled         bool     `json:"settled"`
	SettleError     string   `json:"settle_error,omitempty"`
	ContentChanging bool     `json:"content_changing,omitempty"`
}

// RenderIssues omits page-controlled text (selectors and script messages) so
// the same layout and readiness findings are safe to include in service logs.
func (f Frame) RenderIssues() []string {
	var issues []string
	if !f.Settled {
		reason := f.SettleError
		if reason == "" {
			reason = "未收到页面绘制确认"
		}
		issues = append(issues, reason)
	}
	if f.Blank {
		issues = append(issues, "首屏没有可见内容")
	}
	if f.Overflow > 0 {
		issues = append(issues, fmt.Sprintf("横向溢出 %dpx", f.Overflow))
	}
	if len(f.Obscured) > 0 {
		var top, bottom bool
		for _, element := range f.Obscured {
			top = top || strings.HasSuffix(element, " top") || strings.HasSuffix(element, " top/bottom")
			bottom = bottom || strings.HasSuffix(element, " bottom") || strings.HasSuffix(element, " top/bottom")
		}
		bar := "上下栏"
		if top && !bottom {
			bar = "顶栏"
		} else if bottom && !top {
			bar = "底栏"
		}
		issues = append(issues, fmt.Sprintf("%d 个元素被%s遮挡", len(f.Obscured), bar))
	}
	return issues
}

type AuditRenderer interface {
	RenderAppAudit(context.Context, PreviewSource, *AuditSample) ([]Frame, error)
}
