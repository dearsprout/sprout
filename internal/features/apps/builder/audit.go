package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/features/apps"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/apps/dynamic"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

const (
	captureTimeout = 150 * time.Second
	visualTimeout  = 210 * time.Second
	visualRetries  = 1
	// Include Retry-After and leave time for saving the report after capture.
	auditTimeout      = captureTimeout + (1+visualRetries)*visualTimeout + visualRetries*time.Minute + 30*time.Second
	incompleteSummary = "审查服务未返回有效结论，页面已保留，尚未发布，可以重试。"
	auditFailureLimit = 3
)

var errRepeatedAudit = errors.New(appsdata.RepeatedAuditReason)
var errUpdatedBrief = errors.New("搭建要求已更新，请按最新要求重新 audit")

type Report struct {
	Phase    string                     `json:"phase"`
	Hint     string                     `json:"hint,omitempty"`
	Frames   []appsdata.Frame           `json:"frames"`
	Queries  map[string]json.RawMessage `json:"queries,omitempty"`
	Errors   []string                   `json:"errors,omitempty"`
	Reviews  *Reviews                   `json:"reviews,omitempty"`
	Visual   string                     `json:"visual,omitempty"`
	blockers []blocker
}

// Collect individual reasons before adding frame labels and shortening script
// exceptions. Grouping, frame order and duplicate observations can all vary.
type blocker struct {
	kind, reason, label string
}

func (r *Report) addError(kind, reason, label string) {
	r.Errors = append(r.Errors, reason)
	r.blockers = append(r.blockers, blocker{kind, reason, label})
}

func (r *Report) recordFailures(ctx context.Context, b *appsdata.Build) {
	if len(r.blockers) == 0 {
		b.AuditFailure = nil
		return
	}
	var reasons, labels, kinds []string
	for _, issue := range r.blockers {
		reasons = append(reasons, strings.TrimSpace(issue.reason))
		labels = append(labels, issue.label)
		kinds = append(kinds, issue.kind)
	}
	slices.Sort(reasons)
	slices.Sort(labels)
	slices.Sort(kinds)
	f := &appsdata.AuditFailure{Digest: digest(encode(slices.Compact(reasons))), Count: 1}
	if prev := b.AuditFailure; prev != nil && prev.Digest == f.Digest {
		f.Count += prev.Count
	}
	b.AuditFailure = f
	log := telemetry.Logger(ctx).With("categories", slices.Compact(kinds), "count", f.Count)
	switch f.Count {
	case auditFailureLimit - 1:
		r.Hint = "相同检查已连续两次未通过。请先核对 errors 中的原因，没有新依据就以 failure 退出并说明原因。"
	case auditFailureLimit:
		f.Summary = fmt.Sprintf("应用检查连续三次未通过（%.100s），未发布。", strings.Join(slices.Compact(labels), "、"))
		log = log.With("reason", appsdata.RepeatedAuditReason)
	}
	log.InfoContext(ctx, "app audit blocked")
}

func Audit(ctx context.Context, r appsdata.AuditRenderer, kind string, src dynamicdata.Source) (Report, error) {
	page, err := expandPage(kind, src.HTML)
	if err != nil {
		return Report{}, err
	}
	src.HTML = page
	return auditApp(ctx, r, kind, src, "", nil)
}

func auditQuery(program string, def dynamicdata.Definition, state json.RawMessage, now time.Time) appsdata.PreviewQuery {
	return func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		call := dynamicdata.Call{Name: name, Args: args}
		if err := call.Normalize(false); err != nil {
			return nil, err
		}
		out, err := dynamic.Evaluate(ctx, program, def, call, state, false, now, dynamicdata.Execution{})
		if err != nil {
			return nil, err
		}
		return json.Marshal(dynamicdata.Reply{Data: out.Data, Revision: 1})
	}
}

func auditApp(ctx context.Context, r appsdata.AuditRenderer, kind string, src dynamicdata.Source, accent string, args tool.Arguments) (Report, error) {
	report := Report{Phase: "验证"}
	if r == nil {
		return report, appsdata.ErrPreviewUnavailable
	}
	var sample *appsdata.AuditSample
	if args.Has("sample_state") {
		if kind != "dynamic" || !dynamicdata.ValidObject(args["sample_state"], dynamicdata.MaxState) {
			return report, errors.New("sample_state 仅适用于动态应用，需要不超过 128 KiB 的 JSON 对象")
		}
		sample = &appsdata.AuditSample{}
	}
	if args.Has("sample_script") {
		script := args.Text("sample_script")
		if kind != "static" || strings.TrimSpace(script) == "" || len(script) > dynamicdata.MaxProgram {
			return report, errors.New("sample_script 仅适用于静态应用，需要不超过 64 KiB 的非空经典脚本")
		}
		sample = &appsdata.AuditSample{Script: script}
	}
	view := appsdata.PreviewSource{HTML: src.HTML, Dynamic: kind == "dynamic", Accent: accent}
	if kind == "static" {
		if _, err := apps.BuildStaticHTML(ctx, "audit", src.Title, src.HTML); err != nil {
			report.addError("source", err.Error(), "静态页面校验失败")
		}
	} else {
		normalized, def, err := dynamic.InspectSource(ctx, src)
		if err != nil {
			report.addError("source", err.Error(), "动态应用源码校验失败")
			// The page and the server are separate compilation units. A broken
			// page must not hide server-query diagnostics in the same audit.
			if normalized, err = src.Normalize(); err == nil {
				def, err = dynamic.Inspect(ctx, normalized.Program)
			}
		}
		if err == nil {
			now := time.Now()
			view.Query = auditQuery(normalized.Program, def, normalized.InitialState, now)
			if sample != nil {
				sample.Query = auditQuery(normalized.Program, def, args["sample_state"], now)
			}
			report.Queries = map[string]json.RawMessage{}
			for _, q := range def.Queries {
				if sample != nil {
					if _, err := sample.Query(ctx, q, nil); err != nil {
						report.addError("query", "sample_state "+q+": "+err.Error(), "样例查询失败")
					}
				}
				data, err := view.Query(ctx, q, nil)
				if err != nil {
					report.addError("query", q+": "+err.Error(), "初始查询失败")
					continue
				}
				report.Queries[q] = data
			}
		}
	}
	if sample != nil && view.Dynamic && sample.Query == nil {
		// The renderer rejects queries with no bridge. The page can still
		// supply useful screenshots alongside the program diagnostics.
		report.addError("query", "sample_state 无法初始化只读查询", "样例查询失败")
	}
	frames, err := r.RenderAppAudit(ctx, view, sample)
	if err != nil {
		return report, err
	}
	want := 4
	if sample != nil {
		want += 2
	}
	if len(frames) != want {
		return report, errors.New("审计未生成完整截图")
	}
	report.Frames = frames
	for _, f := range frames {
		issues := f.RenderIssues()
		for _, reason := range issues {
			report.blockers = append(report.blockers, blocker{"render", reason, reason})
		}
		// Keep full messages in script_errors, with a bounded excerpt per
		// failure so a large page exception cannot dominate the summary.
		for _, message := range f.Errors {
			report.blockers = append(report.blockers, blocker{"script", message, "页面脚本或只读桥出错"})
			issues = append(issues, fmt.Sprintf("%.160s", message))
		}
		if len(issues) > 0 {
			report.Errors = append(report.Errors, fmt.Sprintf("%s %d×%d %s %s", f.State, f.Width, f.Height, f.Theme, strings.Join(issues, "，")))
		}
	}
	return report, nil
}

// The visual pass receives only the design brief and screenshot diagnostics.
// The builder also retains its query results when reading its own images.
type visualInput struct {
	Plan struct {
		Design map[string]string `json:"design_brief"`
	} `json:"plan"`
	DesignReview bool `json:"design_review"`
	Report
}

func (x *run) visualInput(report Report) string {
	in := visualInput{Report: report, DesignReview: !x.build.DesignReviewed}
	in.Plan.Design = x.build.Plan.Design
	return encode(in)
}

func completeFrames(n int) bool { return n == 4 || n == 6 }

// An unchanged draft can reuse its capture during retry or reconsideration. The sample
// itself stays out of the build record and the reviewer input.
func (x *run) capture(ctx context.Context, src dynamicdata.Source, key, accent string, args tool.Arguments) (Report, []media.ModelImage, error) {
	b := x.build
	captureKey := digest(encode([]any{key, accent, args["sample_state"], args["sample_script"]}))
	var report Report
	if b.CaptureDigest == captureKey && completeFrames(len(b.Images)) &&
		json.Unmarshal(b.Diagnostics, &report) == nil && len(report.Frames) == len(b.Images) && len(report.Errors) == 0 {
		if images, err := x.images(ctx); err == nil {
			report.Reviews, report.Hint = nil, ""
			return report, images, nil
		}
	}
	limited, cancel := context.WithTimeout(ctx, captureTimeout)
	defer cancel()
	report, err := auditApp(limited, x.Renderer, b.Brief.Kind, src, accent, args)
	if err != nil {
		return report, nil, err
	}
	b.Images = nil
	var images []media.ModelImage
	for _, frame := range report.Frames {
		img, _, err := media.PrepareModelImage(frame.PNG)
		if err != nil {
			return report, nil, err
		}
		ref, err := x.Files.SaveModelImage(ctx, x.Work.SessionID, img)
		if err != nil {
			return report, nil, err
		}
		b.Images = append(b.Images, ref)
		images = append(images, img)
	}
	b.Diagnostics = json.RawMessage(encode(report))
	if len(report.Errors) == 0 {
		b.CaptureDigest = captureKey
		if err := x.save(ctx, b); err != nil {
			return report, nil, err
		}
	} else {
		// Blockers and counters are committed together with the receipt.
		x.build = b
	}
	return report, images, nil
}

func reviewReasons(args tool.Arguments) (map[string]string, error) {
	if !args.Has("reconsideration") {
		return nil, nil
	}
	var reasons map[string]string
	if json.Unmarshal(args["reconsideration"], &reasons) != nil || len(reasons) == 0 {
		return nil, errors.New("请按 content 或 security 提供审查依据")
	}
	for role, reason := range reasons {
		reasons[role] = strings.Join(strings.Fields(reason), " ")
		if (role != "content" && role != "security") || !appsdata.ValidText(reasons[role], maxReviewReason) {
			return nil, errors.New("请按 content 或 security 提供非空审查依据，每项最多 800 字")
		}
	}
	return reasons, nil
}

func (x *run) audit(ctx context.Context, call tool.Call, args tool.Arguments) (tool.Result, error) {
	b := x.build
	// The final save seals the report and both counters together. A crash
	// before the tool receipt commits must not charge this call again.
	if call.InFlight != nil && b.AuditCallID != "" && b.AuditCallID == call.ID && b.AuditStep == call.Step {
		return x.auditResult(), nil
	}
	// The inbox cursor cannot advance while a tool receipt is open. If a
	// correction was already applied before a crash, do not rerun that call.
	if call.InFlight != nil && b.InputSeq > agent.Current(ctx).Cursor.Offsets["1"] {
		return problem(errUpdatedBrief), nil
	}
	reasons, err := reviewReasons(args)
	if err != nil {
		return problem(err), nil
	}
	b.EditsSinceAudit = 0
	if b.CaptureDigest == "" {
		b.InvalidateAudit()
		b.Diagnostics = json.RawMessage("{}")
	} else {
		b.AuditCallID, b.AuditStep, b.AuditDigest = "", 0, ""
	}
	if err := x.save(ctx, b); err != nil {
		return tool.Result{}, err
	}
	src, key, err := x.source()
	if err != nil {
		return problem(err), nil
	}
	var accent string
	if settings, ok := x.store.(appsdata.Appearance); ok {
		avatar, err := settings.Avatar(ctx)
		if err != nil {
			return problem(err), nil
		}
		accent = avatar.AppAccent()
	}
	report, images, err := x.capture(ctx, src, key, accent, args)
	if err != nil {
		var persistence *agent.PersistenceError
		if ctx.Err() != nil || errors.As(err, &persistence) {
			return tool.Result{}, err
		}
		return problem(err), nil
	}
	if len(report.Errors) == 0 {
		if err := x.review(ctx, src, images, &report, reasons); err != nil {
			return tool.Result{}, err
		}
	}
	// Do not seal a stale result. Since will deliver the updated brief even
	// if this worker stops before the next runner checkpoint.
	if err := x.refreshBrief(ctx); err != nil {
		return tool.Result{}, &agent.PersistenceError{Cause: err}
	}
	if b.InputSeq != x.build.InputSeq {
		return problem(errUpdatedBrief), nil
	}
	b = x.build
	report.recordFailures(ctx, &b)
	b.AuditCallID, b.AuditStep = call.ID, call.Step
	if report.Reviews != nil {
		reviews := report.Reviews
		reviews.Released = b.Rejections == 1 && !reviews.allows(false) && reviews.allows(true)
		if reviews.Released {
			report.Hint = "复审仅余一般改进项，已允许交付。请直接调用 app_builder.exit(success)，把限制记入 verification_notes。"
		} else {
			report.Hint = reviews.hint()
			if report.Hint == "" {
				report.Hint = reviews.contentHint()
			}
		}
	}
	b.Diagnostics = json.RawMessage(encode(report))
	if report.Reviews != nil && report.Reviews.incomplete() {
		b.IncompleteReviews++
	} else {
		b.IncompleteReviews = 0
		if report.Reviews == nil || report.Reviews.passed() || b.Rejections > 0 {
			b.CaptureDigest = ""
		}
		if report.Reviews != nil {
			if report.Reviews.Content.Status == appsdata.ReviewWaived {
				b.ContentReview = &appsdata.ReviewRecord{ReviewResult: report.Reviews.Content, AfterRepair: true,
					InputDigest: digest(encode([]any{"waived", b.ContentReview.InputDigest, key, b.InputSeq})), SourceDigest: appsdata.ReviewSourceDigest(src)}
				for id := range b.ReviewSources {
					if id != b.ContentReview.SourceDigest {
						delete(b.ReviewSources, id)
					}
				}
			}
			if report.Reviews.passed() {
				b.AuditDigest = passDigest(b, key)
			} else {
				b.Rejections++
			}
		}
	}
	if err := x.save(ctx, b); err != nil {
		return tool.Result{}, err
	}
	return x.auditResult(), nil
}

func (x *run) auditResult() tool.Result {
	result := tool.Result{Text: string(x.build.Diagnostics), Images: x.build.Images}
	if !x.build.Reviewed() {
		// These calls ran. The runner must not tell the builder to stop
		// repeating an undispatched call when a review needs a retry.
		result.IsError, result.Status = true, string(toolresult.ToolFailed)
	}
	return result
}

// Also bind the exact reviewed screenshot sequence and the two verdicts.
// Review input digests are independent of file timestamps, exit is not.
func passDigest(b appsdata.Build, key string) string {
	return digest(encode([]any{key, b.Images, b.Diagnostics, b.ContentReview.InputDigest, b.SecurityReview.InputDigest}))
}

func matchesAudit(b appsdata.Build, key string) bool {
	return key != "" && b.Reviewed() && b.AuditDigest == passDigest(b, key)
}
