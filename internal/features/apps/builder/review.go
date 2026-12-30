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
	reviewLimit     = 3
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
	Content  appsdata.ReviewResult `json:"content"`
	Security appsdata.ReviewResult `json:"security"`
}

func (r Reviews) passed() bool {
	return r.Content.Status == appsdata.ReviewPassed && r.Security.Status == appsdata.ReviewPassed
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
		return "审查未通过，请按 reviews 中的问题修复后重新 audit。"
	}
	return ""
}

func rejectedSummary(b appsdata.Build) string {
	var issues []string
	for _, record := range []*appsdata.ReviewRecord{b.ContentReview, b.SecurityReview} {
		if record == nil || record.Status != appsdata.ReviewRejected {
			continue
		}
		for _, issue := range record.Issues {
			if !strings.HasPrefix(issue, "[建议]") {
				issues = append(issues, issue)
			}
		}
	}
	return "应用审查三次未通过，未发布。\n" + strings.Join(issues, "\n")
}

func verdict(text string) appsdata.ReviewResult {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	result := appsdata.ReviewResult{Status: appsdata.ReviewRejected, Issues: []string{}}
	var blocked, duplicate bool
	for i, s := range lines {
		line := strings.TrimSpace(s)
		if i < len(lines)-1 && strings.HasPrefix(line, "VERDICT:") {
			duplicate = true
		}
		must := strings.HasPrefix(line, "[必须修复]")
		if must || strings.HasPrefix(line, "[建议]") {
			result.Issues = append(result.Issues, line)
		}
		blocked = blocked || must
	}
	switch {
	case duplicate:
		result.Issues = append(result.Issues, "审查结论重复")
	case last == "VERDICT: pass" && !blocked:
		result.Status = appsdata.ReviewPassed
	case last != "VERDICT: reject" || !blocked:
		result.Issues = append(result.Issues, "审查未给出一致的明确通过结论")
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

func (x *run) reviewRequests(ctx context.Context, src dynamicdata.Source, sourceDigest string, images []media.ModelImage, report Report, results *Reviews) ([]request, error) {
	b := x.build
	mode := "new"
	if b.Brief.AppID != "" {
		mode = "edit"
	}
	// Keep transient feedback out of the diagnostics. The current evidence,
	// not the timing of parallel jobs or a previous hint, identifies a draft.
	audit := Report{Phase: report.Phase, Frames: report.Frames, Queries: report.Queries}
	content := map[string]any{"mode": mode, "brief": b.Brief, "answer": b.Answer, "plan": b.Plan, "source": src, "audit": audit}
	if err := x.addStyleContext(ctx, content); err != nil {
		return nil, &agent.PersistenceError{Cause: err}
	}
	capabilities := b.Plan.Capabilities
	if capabilities == nil {
		capabilities = []dynamicdata.Capability{}
	}
	security := map[string]any{"mode": mode, "brief": b.Brief, "plan": map[string]any{"capabilities": capabilities}, "source": src}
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
		prompt := promptdata.Resolve(ctx, "app-builder/"+item.id)
		if item.id == contentID {
			prompt = promptdata.Resolve(ctx, "app-builder/review-"+b.Brief.Kind) + "\n\n" + prompt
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
		if last != nil && (last.Status == appsdata.ReviewPassed || last.Status == appsdata.ReviewRejected) {
			if previous, ok := b.ReviewSources[last.SourceDigest]; ok {
				if last.NeedsFull {
					item.payload["previous_review"] = map[string]any{"issues": last.Issues, "diff": sourceDiff(previous, src)}
				} else if last.InputDigest == key && last.SourceDigest == sourceDigest {
					*item.result = last.ReviewResult
					continue
				} else {
					item.payload["repair"] = map[string]any{"issues": last.Issues, "diff": sourceDiff(previous, src)}
					prompt += "\n\n" + repairPrompt
				}
			}
		}
		*item.result = appsdata.ReviewResult{Status: appsdata.ReviewIncomplete, Issues: []string{}}
		req := x.observation(item.id, prompt, encode(item.payload), item.images)
		req.digest = key
		requests = append(requests, req)
	}
	if !x.Agent.Model.ImageInput && !b.DesignReviewed && b.IncompleteReviews == 0 {
		requests = append(requests, x.observation(visualID, promptdata.Resolve(ctx, "app-builder/"+visualID), x.visualInput(Report{Frames: report.Frames}), images))
	}
	return requests, nil
}

// The workers only see immutable inputs. The caller is the sole owner of
// build state and checkpoints each completed decision under the work lease.
func (x *run) review(ctx context.Context, src dynamicdata.Source, images []media.ModelImage, report *Report) error {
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
	requests, err := x.reviewRequests(ctx, src, sourceDigest, images, *report, results)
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
				reply.text, reply.err = req.observe(telemetry.With(workers, "observation", req.id), req.task)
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
			if errors.Is(reply.err, job.ErrLease) {
				stopped = reply.err
				cancel()
			}
			continue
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
			record := &appsdata.ReviewRecord{ReviewResult: verdict(reply.text), InputDigest: reply.digest, SourceDigest: sourceDigest}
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
