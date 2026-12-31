package contract

import (
	"context"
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
	TailEvidence    bool     `json:"tail_evidence,omitempty"`
	Obscured        []string `json:"safe_area_intersections"`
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
	// Overflow and safe-area intersections are diagnostics, not proof of lost content.
	return issues
}

type AuditRenderer interface {
	RenderAppAudit(context.Context, PreviewSource, *AuditSample) ([]Frame, error)
}
