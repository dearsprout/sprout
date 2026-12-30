package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type designResult struct {
	Status     string               `json:"status"`
	Candidates []data.CandidateInfo `json:"candidates"`
	Note       string               `json:"note"`
	Failed     int                  `json:"failed_count"`
	Unchecked  int                  `json:"unchecked_count"`
}

type rendering struct {
	body, thumbnail                []byte
	prompt, inspection, correction string
	severity                       int
	err                            error
}

func (a *Avatars) inspect(ctx context.Context, request, kind string, refs []media.ImageReference, r *rendering) {
	r.inspection = "unchecked"
	if a.observe == nil {
		return
	}
	msg := agent.Text("user", fmt.Sprintf("<request>%s</request>\n<prompt>%s</prompt>\n<kind>%s</kind>\n<images>1: result", request, r.prompt, kind))
	if addImage(&msg, r.body) != nil {
		return
	}
	if kind != "main" {
		if addImage(&msg, refs[0].Data) != nil {
			return
		}
		msg.SetText(msg.Text() + ", 2: reference")
	}
	msg.SetText(msg.Text() + "</images>")
	limited, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	raw, err := a.observe(limited, true, observation.Task{Prompt: prompts.Resolve(ctx, "avatar/check"), Input: []agent.Item{msg}, Timeout: 35 * time.Second})
	var v struct {
		Pass     *bool
		Severity *int
		Problem  string
	}
	if err != nil || json.Unmarshal(jsonObject(raw), &v) != nil || v.Pass == nil || v.Severity == nil || *v.Severity < 0 || *v.Severity > 3 {
		return
	}
	if *v.Pass {
		r.inspection = "passed"
		return
	}
	if strings.TrimSpace(v.Problem) == "" || strings.ContainsRune(v.Problem, 0) {
		return
	}
	r.inspection, r.severity, r.correction = "fallback", *v.Severity, v.Problem
}

func corrected(ctx context.Context, prompt, problem string) string {
	if problem == "" {
		return prompt
	}
	if len(prompt)+1+len(problem) <= maxPromptBytes {
		return prompt + "\n" + problem
	}
	// When a design already fills the budget, shorten its descriptive part
	// only. Keep the shared constraints and make room for the correction.
	guard := "\n" + strings.TrimSpace(prompts.Resolve(ctx, "avatar/guardrails-main"))
	if !strings.HasSuffix(prompt, guard) {
		guard = ""
	}
	problem = utf8Prefix(problem, min(512, maxPromptBytes-1-len(guard)))
	return utf8Prefix(strings.TrimSuffix(prompt, guard), maxPromptBytes-1-len(problem)-len(guard)) + guard + "\n" + problem
}

func utf8Prefix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func (a *Avatars) render(ctx context.Context, key, kind, request, prompt, correction string, refs []media.ImageReference) rendering {
	var best rendering
	first := 0
	if correction != "" {
		first = 1 // Resume only the throttled correction, never the rejected original.
	}
	for attempt := first; attempt < 2; attempt++ {
		r := rendering{prompt: corrected(ctx, prompt, correction)}
		if len(r.prompt) > maxPromptBytes {
			return rendering{err: media.ErrImageFailed}
		}
		start := time.Now()
		r.body, r.err = a.images.GenerateImage(ctx, media.ImageRequest{Prompt: r.prompt, Format: "png", Key: fmt.Sprintf("%s-%d", key, attempt), References: refs})
		if ctx.Err() != nil {
			return rendering{err: ctx.Err()}
		}
		if r.err == nil && kind == "main" {
			r.thumbnail, r.err = artifacts.ImageThumbnail(r.body, "png")
		}
		if r.err != nil {
			r.body = nil
			attrs := []any{"stage", kind, "duration_ms", time.Since(start).Milliseconds(), "attempt", attempt + 1, "error_kind", imageErrorKind(r.err)}
			var failure *media.ImageFailure
			if errors.As(r.err, &failure) {
				attrs = append(attrs, "reason", failure.Kind)
				if failure.Status != 0 {
					attrs = append(attrs, "http_status", failure.Status)
				}
			}
			slog.InfoContext(ctx, "avatar", attrs...)
			if kind == "main" && attempt == 0 && media.RetryImage(r.err) && ctx.Err() == nil {
				continue
			}
			r.correction = correction
			if best.body != nil {
				best.err = r.err
				return best
			}
			return r
		}
		a.inspect(ctx, request, kind, refs, &r)
		slog.InfoContext(ctx, "avatar", "stage", kind, "duration_ms", time.Since(start).Milliseconds(), "attempt", attempt+1, "result", r.inspection)
		if r.inspection != "fallback" {
			return r
		}
		if best.body == nil || r.severity < best.severity {
			best = r
		}
		correction = r.correction
	}
	return best
}

func imageErrorKind(err error) string {
	switch {
	case errors.Is(err, media.ErrImageLimited):
		return "rate_limit"
	case errors.Is(err, media.ErrImageQuota):
		return "quota"
	case errors.Is(err, media.ErrImageRejected):
		return "rejected"
	case errors.Is(err, media.ErrImageTimeout):
		return "timeout"
	case errors.Is(err, media.ErrImageUnavailable):
		return "unavailable"
	case errors.Is(err, media.ErrImageReferences):
		return "unsupported_reference"
	default:
		return "generation"
	}
}

func signature(w assistantdata.Invocation) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(w.Call.Name+"\x00"+w.Call.Arguments)))
}

func (a *Avatars) Recover(ctx context.Context, w assistantdata.Invocation) (string, bool, error) {
	if !w.InteractiveChat() {
		return "", false, nil
	}
	reply, err := a.store.AvatarReceipt(ctx, w.Work, w.EffectID(), signature(w))
	return reply, reply != "", err
}

func (a *Avatars) design(ctx context.Context, w assistantdata.Invocation, args tool.Arguments) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Minute)
	defer cancel()
	if reply, found, err := a.Recover(ctx, w); found || err != nil {
		return assistantdata.TextResult(reply), err
	}
	caps := a.capabilities(ctx)
	if caps.ImageReason != "" && (!caps.HasImages || args.Has("reference_images") || w.Call.Name == "avatar.edit") {
		return map[string]string{"status": "unavailable", "image_reason": caps.ImageReason}, nil
	}
	in, err := a.input(ctx, w, args)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	plan, err := a.compile(ctx, w.SessionID, in)
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "avatar", "stage", "compile", "duration_ms", time.Since(start).Milliseconds(), "count", in.count)
	results := make([]rendering, len(plan.Options))
	var group sync.WaitGroup
	for i, o := range plan.Options {
		group.Go(func() {
			results[i] = a.render(ctx, fmt.Sprintf("%s-%d", w.EffectID(), i), "main", in.request, o.Prompt, "", in.refs)
		})
	}
	group.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out := designResult{Status: "awaiting_user", Note: *plan.Note}
	candidates := make([]data.Candidate, 0, len(results))
	var fallback *data.Candidate
	var failed error
	var least int
	for i, r := range results {
		if r.err != nil {
			safe := media.ImageGenerationError(r.err)
			if safe == nil {
				safe = media.ErrImageFailed
			}
			if failed == nil || failed == media.ErrImageFailed {
				failed = safe
			}
			if !strings.Contains(out.Note, safe.Error()) {
				out.Note += safe.Error()
			}
			if r.body == nil {
				continue
			}
		}
		o := plan.Options[i]
		c := data.Candidate{CandidateInfo: data.CandidateInfo{ID: record.NewID(), Title: o.Title, Summary: o.Summary}, Species: o.Species, HasLimbs: *o.Limbs, Prompt: r.prompt, Inspection: r.inspection, Data: r.body, Thumbnail: r.thumbnail}
		if r.inspection == "fallback" {
			if fallback == nil || r.severity < least {
				fallback, least = &c, r.severity
			}
			continue
		}
		if r.inspection == "unchecked" {
			out.Unchecked++
		}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		if fallback == nil {
			if failed != nil {
				return nil, failed
			}
			return nil, media.ErrImageFailed
		}
		candidates = append(candidates, *fallback)
		out.Note += "生成的图片均未通过检查，仅保留问题最轻的一张供参考。"
	}
	if out.Unchecked > 0 {
		out.Note += fmt.Sprintf("有 %d 张图片未能检查。", out.Unchecked)
	}
	out.Failed = in.count - len(candidates)
	for _, c := range candidates {
		out.Candidates = append(out.Candidates, c.CandidateInfo)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if err = a.store.SaveAvatarCandidates(ctx, w.Work, w.EffectID(), signature(w), in.request, string(raw), candidates); err != nil {
		return nil, err
	}
	return assistantdata.TextResult(raw), nil
}
