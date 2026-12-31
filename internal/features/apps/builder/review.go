package builder

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const (
	reviewLimit     = 2
	incompleteLimit = 2
	contentID       = "review-content"
	securityID      = "review-security"
	visualID        = "visual-check"
)

var (
	errReviewIncomplete = errors.New(appsdata.ReviewIncompleteReason)
	errReviewRejected   = errors.New(appsdata.ReviewRejectedReason)
)

type Reviews struct {
	Unavailable map[string]string     `json:"unavailable,omitempty"`
	Released    bool                  `json:"releasedWithImprovements,omitempty"`
	Content     appsdata.ReviewResult `json:"content"`
	Security    appsdata.ReviewResult `json:"security"`
}

func (r *Reviews) unavailable(id, reason string) {
	if r.Unavailable == nil {
		r.Unavailable = map[string]string{}
	}
	name := "内容"
	if id == securityID {
		name = "安全"
	}
	r.Unavailable[name] = reason
}

func (r Reviews) passed() bool { return r.allows(r.Released) }

func (r Reviews) allows(allowImprovements bool) bool {
	allows := func(status string) bool {
		return status == appsdata.ReviewPassed || allowImprovements && status == appsdata.ReviewImprove
	}
	switch r.Content.Status {
	case appsdata.ReviewPassed, appsdata.ReviewWaived, appsdata.ReviewAdvisory, appsdata.ReviewUnavailable:
		return allows(r.Security.Status)
	}
	return false
}

func (r Reviews) incomplete() bool {
	return r.Content.Status == appsdata.ReviewIncomplete || r.Security.Status == appsdata.ReviewIncomplete
}

func (r Reviews) hint() string {
	if r.incomplete() {
		var missing []string
		if r.Content.Status == appsdata.ReviewIncomplete {
			missing = append(missing, "内容")
		}
		if r.Security.Status == appsdata.ReviewIncomplete {
			missing = append(missing, "安全")
		}
		return strings.Join(missing, "和") + "审查未完成，请勿改稿，用相同参数再调用一次 audit。"
	}
	if !r.passed() {
		return "安全审查未通过，请集中修复风险，误判可在 reconsideration.security 中提供依据。"
	}
	return ""
}

// Legacy reports sometimes put a code location before the user impact.
func reviewImpact(issue string) string {
	text := strings.TrimSpace(strings.TrimPrefix(issue, "[必须修复]"))
	first, _, _ := strings.Cut(text, "。")
	if strings.ContainsAny(first, "<>`") || strings.Contains(first, "index.html") || strings.Contains(first, "server.js") || strings.Contains(first, "行") && strings.Contains(first, "第") {
		if _, rest, ok := strings.Cut(first, "："); ok {
			first = rest
		}
	}
	if len([]rune(first)) > 50 {
		if _, impact, ok := strings.Cut(first, "，导致"); ok && len([]rune(impact)) >= 5 {
			first = impact
		}
	}
	first = strings.TrimSpace(first)
	if first == "" || len([]rune(first)) > 120 || strings.ContainsAny(first, "<>`/\\") || strings.Contains(first, "index.html") || strings.Contains(first, "server.js") {
		return "具体问题请查看活动中的审查详情"
	}
	return first
}

func rejectedSummary(b appsdata.Build) string {
	var issues []string
	for i, record := range []*appsdata.ReviewRecord{b.ContentReview, b.SecurityReview} {
		if record == nil || record.Status != appsdata.ReviewRejected {
			continue
		}
		for _, issue := range record.Issues {
			if strings.HasPrefix(issue, "[必须修复]") {
				summary := reviewImpact(issue)
				label := []string{"内容", "安全"}[i]
				issues = append(issues, label+"审查未通过，"+summary+"。")
				break
			}
		}
	}
	if len(issues) == 0 {
		issues = append(issues, "复审未提供具体原因。")
	}
	return strings.Join(issues, "") + "本次修改未发布，可以继续重试。"
}

func incompleteReason(b appsdata.Build) string {
	var report Report
	if json.Unmarshal(b.Diagnostics, &report) != nil || report.Reviews == nil {
		return incompleteSummary
	}
	var missing []string
	if report.Reviews.Content.Status == appsdata.ReviewIncomplete {
		missing = append(missing, "内容")
	}
	if report.Reviews.Security.Status == appsdata.ReviewIncomplete {
		missing = append(missing, "安全")
	}
	if len(missing) == 0 {
		return incompleteSummary
	}
	for i, name := range missing {
		reason := report.Reviews.Unavailable[name]
		if reason == "" {
			reason = "未返回有效结论"
		}
		missing[i] = name + "审查" + reason
	}
	return strings.Join(missing, "，") + "。本次未发布，草稿已保留，可以重试。"
}

func (r Reviews) contentHint() string {
	if r.Content.Status == appsdata.ReviewUnavailable {
		return "内容审查不可用，按现有证据验收并注明缺项，无需重试内容审查。"
	}
	for _, issue := range r.Content.Issues {
		if strings.HasPrefix(issue, "[P0]") {
			return "核实 P0。确认后集中修复一次并重新检查，误判可直接提交。P1/P2 不单独返工。"
		}
	}
	return ""
}

// Only the content lane can turn findings into advice. Older in-flight
// prompts may still emit the former severity labels.
func contentVerdict(text string) appsdata.ReviewResult {
	result := appsdata.ReviewResult{Status: appsdata.ReviewIncomplete, Issues: []string{}}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		for _, pair := range [][2]string{{"[P0]", "[P0]"}, {"[P1]", "[P1]"}, {"[P2]", "[P2]"}, {"[必须修复]", "[P0]"}, {"[需改进]", "[P1]"}, {"[建议]", "[P2]"}} {
			if body, ok := strings.CutPrefix(line, pair[0]); ok && strings.TrimSpace(body) != "" {
				result.Status = appsdata.ReviewAdvisory
				result.Issues = append(result.Issues, pair[1]+" "+strings.TrimSpace(body))
				break
			}
		}
	}
	if len(result.Issues) == 0 && (strings.TrimSpace(text) == "NO_FINDINGS" || verdict(text).Status == appsdata.ReviewPassed) {
		result.Status = appsdata.ReviewPassed
	}
	return result
}

func (r request) decision(text string) appsdata.ReviewResult {
	if r.id == contentID {
		return contentVerdict(text)
	}
	return verdict(text)
}

func verdict(text string) appsdata.ReviewResult {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	result := appsdata.ReviewResult{Status: appsdata.ReviewRejected, Issues: []string{}}
	var blocked, improve, invalid bool
	for i, s := range lines {
		line := strings.TrimSpace(s)
		if i < len(lines)-1 && strings.HasPrefix(line, "VERDICT:") {
			invalid = true
		}
		must := strings.HasPrefix(line, "[必须修复]")
		minor := strings.HasPrefix(line, "[需改进]")
		if (must || minor) && strings.TrimSpace(line[strings.Index(line, "]")+1:]) == "" {
			invalid = true
		}
		improve = improve || minor
		if must || minor || strings.HasPrefix(line, "[建议]") {
			result.Issues = append(result.Issues, line)
		}
		blocked = blocked || must
	}
	// A malformed report is a failed observation, never evidence against the draft.
	passed := last == "VERDICT: pass" && !blocked && !improve
	needsWork := last == "VERDICT: improve" && improve && !blocked
	rejected := last == "VERDICT: block" && blocked
	if invalid || (!passed && !needsWork && !rejected) {
		return appsdata.ReviewResult{Status: appsdata.ReviewIncomplete, Issues: []string{}}
	}
	if needsWork {
		result.Status = appsdata.ReviewImprove
	} else if passed {
		result.Status = appsdata.ReviewPassed
	}
	return result
}

// One replacement per changed file, including deletions. Trim identical
// prefixes and suffixes so a single-line page needn't be sent twice.
type change struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func sourceDiff(previous, current dynamicdata.Source) []change {
	diff := []change{}
	for _, f := range []struct{ name, from, to string }{
		{"index.html", previous.HTML, current.HTML},
		{"server.js", previous.Program, current.Program},
		{"state.json", string(previous.InitialState), string(current.InitialState)},
	} {
		if f.from == f.to {
			continue
		}
		a, b := []rune(f.from), []rune(f.to)
		line, column := 1, 1
		for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
			column++
			if a[0] == '\n' {
				line++
				column = 1
			}
			a, b = a[1:], b[1:]
		}
		for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
			a, b = a[:len(a)-1], b[:len(b)-1]
		}
		diff = append(diff, change{f.name, line, column, string(a), string(b)})
	}
	return diff
}

type request struct {
	lookup  func(context.Context, string) []string
	full    string
	id      string
	digest  string
	observe func(context.Context, observation.Task) (string, error)
	task    observation.Task
}

func (x *run) observation(id, prompt, input string, images []media.ModelImage) request {
	observe := x.ObserveImages
	if id == securityID {
		observe = x.ObserveText
	}
	return request{id: id, observe: observe, task: observation.Task{
		Prompt: prompt, Thinking: llm.ThinkingDisabled,
		Input:   []agent.Item{agent.Text("user", input).WithImages(images).WithQuoted(true)},
		Timeout: visualTimeout, ProviderRetries: visualRetries,
	}}
}

func (x *run) reviewRequests(ctx context.Context, src dynamicdata.Source, sourceDigest string, images []media.ModelImage, report Report, results *Reviews, reasons map[string]string) ([]request, error) {
	b := x.build
	mode := "new"
	if b.Brief.AppID != "" {
		mode = "edit"
		if b.Brief.UpgradeToDynamic {
			mode = "upgrade"
		}
	}
	// Keep transient feedback out of the diagnostics. The current evidence,
	// not the timing of parallel jobs or a previous hint, identifies a draft.
	audit := Report{Phase: report.Phase, Frames: report.Frames, Queries: report.Queries}
	content := map[string]any{"mode": mode, "brief": b.Brief, "answer": b.Answer, "source": src, "audit": audit}
	if b.ContentReview != nil && !b.ContentReview.NeedsFull && b.ContentReview.InputDigest != "" && b.ContentReview.SourceDigest != "" {
		switch b.ContentReview.Status {
		case appsdata.ReviewPassed, appsdata.ReviewAdvisory, appsdata.ReviewUnavailable, appsdata.ReviewWaived, appsdata.ReviewImprove, appsdata.ReviewRejected:
			if b.ContentReview.SourceDigest == sourceDigest && b.Rejections == 0 {
				results.Content = b.ContentReview.ReviewResult
				break
			}
			results.Content = appsdata.ReviewResult{Status: appsdata.ReviewWaived, Issues: []string{}}
		}
	}
	capabilities := b.Plan.Capabilities
	if capabilities == nil {
		capabilities = []dynamicdata.Capability{}
	}
	security := map[string]any{"mode": mode, "brief": b.Brief, "plan": map[string]any{"capabilities": capabilities}, "source": src}
	if mode == "edit" && b.Base != "" {
		base, version, def, err := x.store.AppBuildSource(ctx, b.Brief)
		if err != nil {
			return nil, &agent.PersistenceError{Cause: err}
		}
		if version == b.Base {
			base.HTML = icons.ShortenIllustrations(base.HTML)
			// Live user state is mutable and cannot be edited by the builder.
			base.InitialState = src.InitialState
			diff := reviewDiff(base, src)
			needsFull := b.ContentReview != nil && b.ContentReview.NeedsFull || b.SecurityReview != nil && b.SecurityReview.NeedsFull
			if contextLines := excerpts(src, diff); !needsFull && len(contextLines) > 0 && len(encode(contextLines))+len(encode(diff)) < len(encode(src))/2 {
				delete(content, "source")
				content["current_excerpts"] = contextLines
				if base.Program == src.Program && encode(def.Capabilities) == encode(b.Plan.Capabilities) {
					old, ok := outsideStyles(base.HTML)
					next, valid := outsideStyles(src.HTML)
					if ok && valid && old == next && base.HTML != src.HTML {
						delete(security, "source")
						security["current_excerpts"] = contextLines
					}
				}
			}
			content["published_diff"], security["published_diff"] = diff, diff
		}
	}
	if b.Answer != "" {
		security["answer"] = b.Answer
	}
	if len(b.ResumeMessages) > 0 {
		content["resume_messages"], security["resume_messages"] = b.ResumeMessages, b.ResumeMessages
	}
	var requests []request
	repairPrompt := promptdata.Resolve(ctx, "app-builder/review-repair")
	for _, item := range []struct {
		id      string
		payload map[string]any
		images  []media.ModelImage
		last    *appsdata.ReviewRecord
		result  *appsdata.ReviewResult
	}{
		{contentID, content, images, b.ContentReview, &results.Content},
		{securityID, security, nil, b.SecurityReview, &results.Security},
	} {
		if item.id == contentID && results.Content.Status != "" {
			continue
		}
		prompt := promptdata.Resolve(ctx, "app-builder/"+item.id)
		if item.id == contentID {
			prompt = promptdata.Resolve(ctx, "app-builder/review-"+b.Brief.Kind) + "\n\n" + prompt
		}
		if reason := reasons[strings.TrimPrefix(item.id, "review-")]; reason != "" {
			item.payload["reconsideration"] = reason
		}
		// The repair guide and diff are derived from the previous decision.
		// Hash the complete current evidence before adding that history.
		// ModelImage serializes the ordered digests and metadata, never bytes.
		raw, err := json.Marshal([]any{prompt, repairPrompt, item.payload, item.images, b.InputSeq, sourceDigest})
		if err != nil {
			return nil, err
		}
		key := digest(string(raw))
		last := item.last

		if last != nil && (last.Status == appsdata.ReviewPassed || last.Status == appsdata.ReviewRejected || last.Status == appsdata.ReviewImprove) {
			if previous, ok := b.ReviewSources[last.SourceDigest]; ok {
				if last.NeedsFull {
					item.payload["previous_review"] = map[string]any{"issues": last.Issues, "diff": reviewDiff(previous, src)}
				} else if last.InputDigest == key && last.SourceDigest == sourceDigest &&
					(last.Status != appsdata.ReviewImprove || last.AfterRepair == (b.Rejections == 1)) {
					*item.result = last.ReviewResult
					continue
				} else {
					item.payload["repair"] = map[string]any{"issues": last.Issues, "diff": reviewDiff(previous, src)}
					prompt += "\n\n" + repairPrompt
				}
			}
		}
		*item.result = appsdata.ReviewResult{Status: appsdata.ReviewIncomplete, Issues: []string{}}
		req := x.observation(item.id, prompt, encode(item.payload), item.images)
		if _, compact := item.payload["current_excerpts"]; compact {
			delete(item.payload, "current_excerpts")
			item.payload["source"] = src
			req.full = encode(item.payload)
		}
		if !b.FromIdea && x.Work.DelegationRecipientID != "" {
			req.lookup = x.userIntent
		}
		req.digest = key
		requests = append(requests, req)
	}
	if b.Rejections == 0 && !x.Agent.Model.ImageInput && !b.DesignReviewed && b.IncompleteReviews == 0 {
		requests = append(requests, x.observation(visualID, promptdata.Resolve(ctx, "app-builder/"+visualID), x.visualInput(Report{Frames: report.Frames}), images))
	}
	return requests, nil
}

// The workers only see immutable inputs. The caller is the sole owner of
// build state and checkpoints each completed decision under the work lease.
func (x *run) review(ctx context.Context, src dynamicdata.Source, images []media.ModelImage, report *Report, reasons map[string]string) error {
	// Bind the expanded source too, so an illustration catalogue change
	// cannot hit a decision for the same short name.
	sourceDigest := appsdata.ReviewSourceDigest(src)
	if sourceDigest == "" {
		return errors.New("无法生成审查源码摘要")
	}
	src.HTML = icons.ShortenIllustrations(src.HTML)
	if len(src.InitialState) > 0 {
		src.InitialState = json.RawMessage(encode(src.InitialState))
	}
	results := &Reviews{}
	requests, err := x.reviewRequests(ctx, src, sourceDigest, images, *report, results, reasons)
	if err != nil {
		return err
	}
	progress.Phase(ctx, "审查")
	defer func() { progress.Phase(ctx, x.stage()) }()
	workers, cancel := context.WithCancel(ctx)
	defer cancel()
	type response struct {
		request
		text string
		err  error
	}
	done := make(chan response, len(requests))
	for _, req := range requests {
		go func() {
			reply := response{request: req}
			if req.observe == nil {
				reply.err = errors.New("审查岗位不可用")
			} else {
				reply.text, reply.err = req.runReview(telemetry.With(workers, "observation", req.id))
			}
			done <- reply
		}()
	}
	var stopped error
	for range requests {
		reply := <-done
		if stopped != nil {
			continue
		}
		if reply.err != nil {
			if reply.id == contentID || reply.id == securityID {
				reason := "服务请求失败"
				if errors.Is(reply.err, context.DeadlineExceeded) {
					reason = "超时"
				}
				results.unavailable(reply.id, reason)
			}
			if errors.Is(reply.err, job.ErrLease) {
				stopped = reply.err
				cancel()
			}
			if reply.id != contentID || stopped != nil || ctx.Err() != nil {
				continue
			}
			reply.text = ""
		}
		b := x.build
		if reply.id == visualID {
			if strings.TrimSpace(reply.text) == "" {
				continue
			}
			report.Visual = reply.text
			b.DesignReviewed = true
			b.Diagnostics = json.RawMessage(encode(report))
		} else {
			decision := reply.decision(reply.text)
			if reply.id == contentID && decision.Status == appsdata.ReviewIncomplete {
				reason := results.Unavailable["内容"]
				if reason == "" {
					reason = "未返回有效结论"
					results.unavailable(contentID, reason)
				}
				decision = appsdata.ReviewResult{Status: appsdata.ReviewUnavailable, Issues: []string{reason}}
			}
			if decision.Status == appsdata.ReviewIncomplete {
				results.unavailable(reply.id, "未返回格式有效且一致的审查结论")
				continue
			}
			record := &appsdata.ReviewRecord{ReviewResult: decision, AfterRepair: b.Rejections == 1, InputDigest: reply.digest, SourceDigest: sourceDigest}
			if reply.id == contentID {
				b.ContentReview, results.Content = record, record.ReviewResult
			} else {
				b.SecurityReview, results.Security = record, record.ReviewResult
			}
			// Keep only referenced snapshots. Both decisions normally share one.
			sources := map[string]dynamicdata.Source{sourceDigest: src}
			for _, r := range []*appsdata.ReviewRecord{b.ContentReview, b.SecurityReview} {
				if r != nil && r.SourceDigest != sourceDigest {
					if old, ok := b.ReviewSources[r.SourceDigest]; ok {
						sources[r.SourceDigest] = old
					}
				}
			}
			b.ReviewSources = sources
		}
		// A parent cancellation must not erase an already returned decision.
		// Only this partial checkpoint can outlive cancellation, never a pass
		// digest or a counter. SaveAppBuild still requires a live lease.
		save, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := x.persist(save, b)
		finish()
		if err != nil {
			stopped = err
			cancel()
		}
	}
	if stopped != nil {
		return stopped
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report.Reviews = results
	return nil
}
