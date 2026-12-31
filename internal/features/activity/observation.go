package activity

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
)

var invalidSummary = errors.New("invalid activity summary")

func longDetail(detail string) bool {
	// Formatting and the operation label should not turn a short result into a summary.
	if _, result, ok := strings.Cut(detail, "\n\n**结果**　"); ok && strings.HasPrefix(detail, "- ") {
		detail = result
	}
	return utf8.RuneCountInString(detail) > 200
}

// Decode rejects a malformed batch as a unit. The only association the
// model may echo is the local step number, in the original order.
func Decode(job data.Observation, text string) (*data.Summary, error) {
	if len(text) > 24000 {
		return nil, invalidSummary
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	var out data.Summary
	switch job.Kind {
	case data.ApprovalSummary:
		var fields struct {
			Title       string `json:"title"`
			Explanation string `json:"explanation"`
		}
		if d.Decode(&fields) != nil || !approvalLine(fields.Title, 64) || !approvalLine(fields.Explanation, 40) {
			return nil, invalidSummary
		}
		out.Title, out.Explanation = strings.TrimSpace(fields.Title), strings.TrimSpace(fields.Explanation)
		if job.Approval.Category == "websites" && !mentionsHost(out.Title, job.Approval.Host) {
			out.Title = ""
		}
	case data.ThreadSummary:
		if d.Decode(&out.Header) != nil {
			return nil, invalidSummary
		}
		out.Title = line(out.Title, 60)
		out.Subtitle = line(out.Subtitle, 80)
		out.StatusTitle = line(out.StatusTitle, 40)
		if out.Title == "" || out.Title == "处理请求" || out.Subtitle == "" || out.StatusTitle == "" {
			return nil, invalidSummary
		}
	case data.StepSummary:
		var batch struct {
			Actions []data.ActionText `json:"actions"`
		}
		if d.Decode(&batch) != nil || len(batch.Actions) != len(job.Input.Steps) || len(batch.Actions) == 0 {
			return nil, invalidSummary
		}
		out.Actions = batch.Actions
		for i, a := range out.Actions {
			a.Title = line(a.Title, 60)
			if (a.Title == "执行本机命令" || a.Title == "运行本机命令") && job.Input.Steps[i].Title != "" {
				a.Title = line(job.Input.Steps[i].Title, 60)
			}
			a.Subtitle = line(a.Subtitle, 80)
			a.Report = Clean(a.Report, 300)
			if detail := job.Input.Steps[i].Detail; detail != "" && !longDetail(detail) {
				a.Report = detail
			}
			if a.Index != job.Input.Steps[i].Index || a.Title == "" || a.Title == "执行操作" || a.Subtitle == "" || a.Subtitle == "已返回结果" || a.Report == "" {
				return nil, invalidSummary
			}
			out.Actions[i] = a
		}
	case data.FinishSummary:
		if d.Decode(&out.Finish) != nil {
			return nil, invalidSummary
		}
		out.Message = Summary(out.Message)
		out.Reason = line(out.Reason, 100)
		if out.Message == "" || (out.Status != "success" && out.Status != "failed") || (job.Input.FinishStatus == "failed" && out.Status != "failed") {
			return nil, invalidSummary
		}
		if out.Status == "success" {
			out.Reason = ""
		}
	default:
		return nil, invalidSummary
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return nil, invalidSummary
	}
	return &out, nil
}
