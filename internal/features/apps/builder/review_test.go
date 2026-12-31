package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type reviewFixture struct {
	budgetStore
	testFiles
	b        appsdata.Build
	png      []byte
	captures int
	out      appsdata.Exit
	reason   string
	html     string
	pages    []appsdata.PublishedPage
	saved    func(appsdata.Build) error
}

func (f *reviewFixture) Read(files.ReadRequest) (files.ReadResult, error) {
	html := `<!doctype html><html lang="zh-CN"><head></head><body>报表</body></html>`
	if f.html != "" {
		html = f.html
	}
	return files.ReadResult{Text: &html, EOF: true}, nil
}
func (f *reviewFixture) SaveModelImage(_ context.Context, _ string, img media.ModelImage) (media.ModelImage, error) {
	img.Data = nil
	return img, nil
}
func (f *reviewFixture) ResolveModelImage(_ context.Context, _ string, img media.ModelImage) (media.ModelImage, error) {
	img.Data = f.png
	return img, nil
}
func (f *reviewFixture) RenderAppAudit(_ context.Context, _ appsdata.PreviewSource, sample *appsdata.AuditSample) ([]appsdata.Frame, error) {
	f.captures++
	frames := make([]appsdata.Frame, 4)
	for i := range frames {
		frames[i] = appsdata.Frame{State: "initial", Settled: true, PNG: f.png}
	}
	if sample != nil {
		for _, theme := range []string{"light", "dark"} {
			frames = append(frames, appsdata.Frame{State: "sample", Width: 390, Height: 1420, Theme: theme, Settled: true, PNG: f.png})
		}
	}
	return frames, nil
}
func (f *reviewFixture) LoadAppBuild(context.Context, workdata.Work) (appsdata.Build, error) {
	return f.b, nil
}
func (f *reviewFixture) SaveAppBuild(_ context.Context, _ workdata.Work, b appsdata.Build) error {
	f.b = b
	if f.saved != nil {
		return f.saved(b)
	}
	return nil
}
func (f *reviewFixture) Finish(_ context.Context, _ workdata.Work, result, reason string) error {
	f.reason = reason
	return json.Unmarshal([]byte(result), &f.out)
}

func (f *reviewFixture) RecentAppPages(context.Context, int) ([]appsdata.PublishedPage, error) {
	return f.pages, nil
}

func passReview(context.Context, observation.Task) (string, error) {
	return "VERDICT: pass", nil
}

func newReview(t *testing.T) (*run, *reviewFixture) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := &reviewFixture{png: buf.Bytes(), b: appsdata.Build{ID: "build", Ready: true, Brief: appsdata.Brief{Kind: "static", Title: "报表"}, Plan: &appsdata.Plan{Design: map[string]string{"hero": "支出"}}}}
	r := &assistantdata.Role{Store: f, Allowed: func(context.Context, rttool.Call) bool { return true }, Agent: agent.Agent{ID: workdata.DelegationAppBuilder, Model: agent.Model{Ref: "test/build", ImageInput: true}, Tools: []string{"*"}}, Input: agent.RunInput{RunID: "build"}, ObserveImages: passReview, ObserveText: passReview}
	r.Work.DelegationRole = workdata.DelegationAppBuilder
	return &run{Service: Service{Renderer: f, Files: f}, Role: r, build: f.b, store: f}, f
}

func auditCall(step int) rttool.Call {
	return rttool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprintf("audit-%d", step), Name: audit, Arguments: "{}"}, Step: step}
}

func runAudit(t *testing.T, x *run, step int) Report {
	t.Helper()
	out, err := x.audit(t.Context(), auditCall(step), nil)
	var r Report
	if err != nil || json.Unmarshal([]byte(out.Text), &r) != nil || r.Reviews == nil || len(out.Images) != 4 || out.IsError == r.Reviews.passed() || x.build.Reviewed() != r.Reviews.passed() {
		t.Fatalf("audit %d: %v %s", step, err, out.Text)
	}
	return r
}

const successArgs = `{"status":"success","summary":"完成","verification_notes":"已核对"}`

func TestConcurrentReviewsAndDesignUsePinnedInputs(t *testing.T) {
	x, f := newReview(t)
	x.Agent.Model.ImageInput = false
	x.build.StylePreferences = "手写体"
	x.build.Answer = "按月"
	f.pages = []appsdata.PublishedPage{{Title: "上周"}}
	ctx := promptdata.WithLookup(t.Context(), func(id string) (string, bool) { return "pinned:" + id, true })
	tracker := progress.New(progress.Snapshot{Current: progress.Step{Kind: progress.Tool, Tool: audit}}, nil)
	ctx = progress.With(ctx, tracker)
	var log bytes.Buffer
	ctx = telemetry.WithLogger(ctx, slog.New(slog.NewJSONHandler(&log, nil)))
	ready := make(chan struct{})
	var calls atomic.Int32
	observe := func(c context.Context, q observation.Task) (string, error) {
		if calls.Add(1) == 3 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Error("serialized observations")
		}
		telemetry.Logger(c).InfoContext(c, "observed")
		if current := workdata.PublicStep(tracker.Snapshot().Current, tooldata.Display{}); current.Label != "正在审查应用" {
			t.Errorf("progress: %+v", current)
		}
		i := q.Input[0]
		if q.Thinking != llm.ThinkingDisabled || q.Timeout != 210*time.Second || q.ProviderRetries != 1 || !i.Quoted || len(q.Proposals) > 0 || strings.Contains(i.Text(), `"repair"`) {
			t.Error("bad observation options")
		}
		switch q.Prompt {
		case "pinned:app-builder/review-static\n\npinned:app-builder/review-content":
			for _, part := range []string{"手写体", "按月", "上周", "支出", `"audit":`, `"source":`, `"mode":"new"`} {
				if !strings.Contains(i.Text(), part) || len(i.Images) != 4 {
					t.Errorf("content missing %s", part)
				}
			}
			return "[建议] 间距\nVERDICT: pass", nil
		case "pinned:app-builder/review-security":
			var payload map[string]json.RawMessage
			if len(i.Images) != 0 || json.Unmarshal([]byte(i.Text()), &payload) != nil || len(payload) != 5 || string(payload["answer"]) != `"按月"` || string(payload["plan"]) != `{"capabilities":[]}` || payload["brief"] == nil || payload["source"] == nil || payload["mode"] == nil {
				t.Errorf("security input: %s", i.Text())
			}
			return "[必须修复] 违规外发\nVERDICT: block", nil
		case "pinned:app-builder/visual-check":
			if len(i.Images) != 4 || strings.Contains(i.Text(), "手写体") || !strings.Contains(i.Text(), `"design_review":true`) {
				t.Error("design context")
			}
			return "设计差距", nil
		default:
			t.Errorf("unknown prompt: %s", q.Prompt)
			return "", nil
		}
	}
	x.ObserveText, x.ObserveImages = observe, observe
	out, err := x.audit(ctx, auditCall(1), nil)
	var r Report
	if err != nil || json.Unmarshal([]byte(out.Text), &r) != nil || r.Reviews == nil || r.Reviews.Content.Status != "passed" || r.Reviews.Security.Status != "rejected" || r.Reviews.Content.Issues[0] != "[建议] 间距" || r.Reviews.Security.Issues[0] != "[必须修复] 违规外发" || r.Visual != "设计差距" || f.b.AuditDigest != "" || f.b.Rejections != 1 || calls.Load() != 3 {
		t.Fatal(err, out.Text)
	}
	if _, err := parseExit(successArgs, f.b); err == nil || !strings.Contains(err.Error(), "审查未通过") {
		t.Fatal("exit accepted rejection", err)
	}
	for _, id := range []string{contentID, securityID, visualID} {
		if !strings.Contains(log.String(), `"observation":"`+id+`"`) {
			t.Fatal(log.String())
		}
	}
}

func TestIndependentInputDigestsRepairAndExit(t *testing.T) {
	x, f := newReview(t)
	f.html = `<!doctype html><html lang="zh-CN"><head></head><body>旧版<img src="sprout-icon:purse"></body></html>`
	var content, security []observation.Task
	x.ObserveImages = func(_ context.Context, q observation.Task) (string, error) {
		content = append(content, q)
		if len(content) == 1 {
			return "[必须修复] 旧版\nVERDICT: block", nil
		}
		return "[建议] 增加留白\nVERDICT: pass", nil
	}
	x.ObserveText = func(ctx context.Context, q observation.Task) (string, error) {
		security = append(security, q)
		return passReview(ctx, q)
	}
	runAudit(t, x, 1)
	f.html = strings.Replace(f.html, "旧版", "新版", 1)
	runAudit(t, x, 2)
	if !f.b.Reviewed() || len(f.b.ReviewSources) != 1 || f.b.Rejections != 1 || len(content) != 2 || len(security) != 2 || strings.Contains(encode(f.b), "data:image/webp") {
		t.Fatal("missing decision or expanded inline illustration")
	}
	for j, q := range []observation.Task{content[1], security[1]} {
		var payload struct {
			Source dynamicdata.Source
			Repair struct {
				Issues []string
				Diff   []change
			}
		}
		if err := json.Unmarshal([]byte(q.Input[0].Text()), &payload); err != nil {
			t.Fatal(err)
		}
		d := payload.Repair.Diff
		if !strings.HasSuffix(q.Prompt, promptdata.Block("app-builder/review-repair")) || len(d) != 1 || d[0].File != "index.html" || d[0].Before != "旧" || d[0].After != "新" || payload.Source.HTML != f.html || len(q.Input[0].Images) != (1-j)*4 || len(payload.Repair.Issues) != 1-j || j == 0 && payload.Repair.Issues[0] != "[必须修复] 旧版" {
			t.Fatal("bad repair", q.Input[0].Text())
		}
	}
	// New capture, identical evidence. A file timestamp alone invalidates
	// exit, but does not change the reviewer's effective input.
	f.modified++
	runAudit(t, x, 3)
	if len(content) != 2 || len(security) != 2 {
		t.Fatal("identical review repeated")
	}
	f.pages = []appsdata.PublishedPage{{Title: "新应用"}}
	runAudit(t, x, 4)
	x.build.StylePreferences = "大字"
	runAudit(t, x, 5)
	x.build.Plan.Design["hero"] = "预算"
	runAudit(t, x, 6)
	var other bytes.Buffer
	if err := png.Encode(&other, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	f.png = other.Bytes()
	runAudit(t, x, 7)
	if len(content) != 6 || len(security) != 2 {
		t.Fatal("content-only changes", len(content), len(security))
	}
	x.build.Plan.Capabilities = []dynamicdata.Capability{{Action: "run", Uses: []string{"search"}}}
	runAudit(t, x, 8)
	if len(content) != 7 || len(security) != 3 {
		t.Fatal("capabilities not reviewed")
	}
	x.build.ApplyInput(1, "改为周报")
	if x.build.Rejections != 0 || x.build.IncompleteReviews != 0 || x.build.ContentReview != nil || x.build.SecurityReview != nil {
		t.Fatal("retained obsolete decisions")
	}
	runAudit(t, x, 9)
	if len(content) != 8 || len(security) != 4 || strings.Contains(content[7].Input[0].Text(), `"repair"`) || strings.Contains(security[3].Input[0].Text(), `"repair"`) {
		t.Fatal("not full reviews")
	}
	it := agent.Assistant("", rttool.Call{ToolCall: llm.ToolCall{ID: "exit", Name: exit, Arguments: successArgs}})
	v, err := x.validate(t.Context(), it)
	if err != nil || v.Hint != "" || len(v.Structured) == 0 || len(content) != 8 || len(security) != 4 {
		t.Fatal("exit reinvoked review or rejected", err, v)
	}
	x.build.Images[0].SHA256 = "changed"
	v, err = x.validate(t.Context(), it)
	if err != nil || v.Hint == "" {
		t.Fatal("different frame accepted")
	}
}

func TestEachReviewRepairsFromItsLastCompletedSource(t *testing.T) {
	x, f := newReview(t)
	f.html = `<!doctype html><html lang="zh-CN"><head></head><body>甲</body></html>`
	runAudit(t, x, 1)
	f.html = strings.Replace(f.html, "甲", "乙", 1)
	x.ObserveImages = func(context.Context, observation.Task) (string, error) {
		return "", context.Canceled // provider stopped, parent is still live
	}
	x.ObserveText = func(context.Context, observation.Task) (string, error) {
		return "[必须修复] 外发\nVERDICT: block", nil
	}
	r := runAudit(t, x, 2)
	if r.Reviews.Content.Status != "incomplete" || r.Reviews.Security.Status != "rejected" ||
		f.b.Rejections != 0 || len(f.b.ReviewSources) != 2 || f.b.Reviewed() {
		t.Fatal("partial audit replaced an earlier decision", r)
	}
	var restored appsdata.Build
	if err := json.Unmarshal([]byte(encode(f.b)), &restored); err != nil {
		t.Fatal(err)
	}
	x.build = restored
	f.html = strings.Replace(f.html, "乙", "丙", 1)
	check := func(before string, issues int) func(context.Context, observation.Task) (string, error) {
		return func(ctx context.Context, q observation.Task) (string, error) {
			var payload struct {
				Repair struct {
					Issues []string
					Diff   []change
				}
			}
			if err := json.Unmarshal([]byte(q.Input[0].Text()), &payload); err != nil {
				t.Error(err)
			}
			d := payload.Repair.Diff
			if len(d) != 1 || d[0].Before != before || d[0].After != "丙" || len(payload.Repair.Issues) != issues {
				t.Errorf("wrong baseline for %s: %+v", before, payload.Repair)
			}
			return passReview(ctx, q)
		}
	}
	x.ObserveImages, x.ObserveText = check("甲", 0), check("乙", 1)
	runAudit(t, x, 3)
	if !f.b.Reviewed() || len(f.b.ReviewSources) != 1 || f.b.IncompleteReviews != 0 || f.captures != 3 {
		t.Fatal("changed draft retained stale evidence")
	}
}

func TestReviewRetryKeepsFramesAndReplaysOnce(t *testing.T) {
	x, f := newReview(t)
	var textCalls int
	x.ObserveText = func(ctx context.Context, q observation.Task) (string, error) {
		textCalls++
		return passReview(ctx, q)
	}
	browser := agent.Agent{ID: "browser", Model: agent.Model{Ref: "test/vision", ImageInput: true, Timeout: 90 * time.Second}, Tools: []string{"*"}}
	script := &llmtest.Script{Replies: []llmtest.Reply{{Err: &llm.HTTPError{StatusCode: 503}}, {Err: context.DeadlineExceeded}, {Response: llm.Response{Message: llm.Assistant("VERDICT: pass")}}}}
	x.ObserveImages = func(ctx context.Context, q observation.Task) (string, error) {
		a, in := observation.Blueprint(browser, q)
		if a.Model.Timeout != 210*time.Second || in.Thinking != llm.ThinkingDisabled || len(in.Input[0].Images) != 4 || len(a.Tools) > 0 || strings.Contains(in.Input[0].Text(), "repair") {
			t.Error("incorrect retry input")
		}
		out, err := runtimetest.New(script, nil).Run(ctx, &a, in, nil)
		if err != nil {
			return "", err
		}
		return out.Final[0].Text(), nil
	}
	r := runAudit(t, x, 1)
	if r.Reviews.Content.Status != "incomplete" || r.Reviews.Security.Status != "passed" || !strings.Contains(r.Hint, "内容审查未完成") || f.b.IncompleteReviews != 1 || f.b.Rejections != 0 || f.b.AuditDigest != "" || f.b.ContentReview != nil || !f.b.SecurityReview.Passed() {
		t.Fatal(r, f.b)
	}
	if _, err := parseExit(successArgs, f.b); err == nil || !strings.Contains(err.Error(), "审查未完成") {
		t.Fatal(err)
	}
	var restored appsdata.Build
	if err := json.Unmarshal([]byte(encode(f.b)), &restored); err != nil {
		t.Fatal(err)
	}
	x.build = restored
	call := auditCall(1)
	call.InFlight = &rttool.Annotations{Idempotent: true}
	out, err := x.audit(t.Context(), call, nil)
	if err != nil || out.Text != string(restored.Diagnostics) || x.build.IncompleteReviews != 1 || len(script.Requests) != 2 {
		t.Fatal("receipt counted twice", err)
	}
	runAudit(t, x, 2)
	if !f.b.Reviewed() || f.b.IncompleteReviews != 0 || f.captures != 1 || textCalls != 1 || len(script.Requests) != 3 || browser.Model.Timeout != 90*time.Second || !reflect.DeepEqual(script.Requests[0], script.Requests[1]) || !reflect.DeepEqual(script.Requests[1], script.Requests[2]) {
		t.Fatalf("captures=%d text=%d vision=%d", f.captures, textCalls, len(script.Requests))
	}
}

func TestReviewLimitsStopBeforeAnotherModelRequest(t *testing.T) {
	for _, mode := range []string{"incomplete", "reject"} {
		t.Run(mode, func(t *testing.T) {
			x, f := newReview(t)
			limit, reason := reviewLimit, errReviewRejected
			var vision, text int
			x.ObserveImages = func(ctx context.Context, q observation.Task) (string, error) {
				vision++
				if mode == "incomplete" {
					return passReview(ctx, q)
				}
				return "[必须修复] 内容遗漏\nVERDICT: block", nil
			}
			x.ObserveText = func(context.Context, observation.Task) (string, error) {
				text++
				if mode == "incomplete" {
					return "", context.DeadlineExceeded
				}
				return "[建议] 美化\n[必须修复] 外发\nVERDICT: block", nil
			}
			if mode == "incomplete" {
				limit, reason = incompleteLimit, errReviewIncomplete
			}
			if err := x.Service.Blueprint(t.Context(), x.Role); err != nil {
				t.Fatal(err)
			}
			model := &llmtest.Script{}
			for n := 1; n <= limit; n++ {
				model.Replies = append(model.Replies, llmtest.Reply{Response: llm.Response{Message: llm.Assistant("", auditCall(n).ToolCall)}})
			}
			_, err := runtimetest.New(model, &agent.MemoryLog{}).Run(t.Context(), &x.Agent, x.Input, nil)
			if !errors.Is(err, reason) {
				t.Fatalf("expected %v, got %v", reason, err)
			}
			if _, err := hook.Dispatch(t.Context(), x.Agent.Hooks, hook.Payload{Event: hook.Failed, Failure: err}); err != nil {
				t.Fatal(err)
			}
			if f.out.Status != "failure" || f.reason != reason.Error() || f.b.Published != "" || f.b.AuditDigest != "" || len(f.b.Images) != 4 || len(model.Requests) != limit || vision != 1 {
				t.Fatal("bad settlement", f.out, f.reason, vision, text)
			}
			if mode == "incomplete" {
				if f.b.Rejections != 0 || f.b.IncompleteReviews != 2 || !strings.Contains(f.out.Summary, "安全审查超时") || !f.b.ContentReview.Passed() || text != 2 || f.captures != 1 {
					t.Fatal("lost completed review", f.b)
				}
			} else if f.b.Rejections != 2 || f.b.IncompleteReviews != 0 || !strings.Contains(f.out.Summary, "内容遗漏") || !strings.Contains(f.out.Summary, "外发") || strings.Contains(f.out.Summary, "美化") || text != 1 {
				t.Fatal("wrong combined rejection", f.out, f.b)
			}
		})
	}
}

func TestPartialReviewSurvivesCancelAndLostLease(t *testing.T) {
	for _, mode := range []string{"cancel", "lease"} {
		t.Run(mode, func(t *testing.T) {
			x, f := newReview(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := error(context.Canceled)
			if mode == "lease" {
				want = job.ErrLease
			}
			f.saved = func(b appsdata.Build) error {
				if b.SecurityReview != nil {
					if mode == "lease" {
						return job.ErrLease
					}
					cancel()
				}
				return nil
			}
			x.ObserveImages = func(c context.Context, q observation.Task) (string, error) {
				<-c.Done()
				return "", c.Err()
			}
			call := auditCall(1)
			if _, err := x.audit(ctx, call, nil); !errors.Is(err, want) {
				t.Fatalf("expected %v, got %v", want, err)
			}
			if f.b.AuditCallID != "" || f.b.AuditDigest != "" || !f.b.SecurityReview.Passed() || f.b.ContentReview != nil || f.b.Rejections != 0 || f.b.IncompleteReviews != 0 || len(f.b.Images) != 4 {
				t.Fatal(f.b)
			}
			var b appsdata.Build
			if err := json.Unmarshal([]byte(encode(f.b)), &b); err != nil {
				t.Fatal(err)
			}
			f.saved = nil
			x.build = b
			x.ObserveImages = passReview
			x.ObserveText = func(context.Context, observation.Task) (string, error) {
				t.Error("completed security repeated")
				return "", nil
			}
			call.InFlight = &rttool.Annotations{Idempotent: true}
			if _, err := x.audit(t.Context(), call, nil); err != nil || !f.b.Reviewed() || f.captures != 1 {
				t.Fatal("bad recovery", err, f.captures)
			}
		})
	}
}

func TestFirstRejectionRequiresRepairBeforeFailureExit(t *testing.T) {
	report := Report{
		Phase: "验证",
		Reviews: &Reviews{
			Content:  appsdata.ReviewResult{Status: appsdata.ReviewPassed},
			Security: appsdata.ReviewResult{Status: appsdata.ReviewRejected, Issues: []string{"[必须修复] index.html:12 将凭据发送到无关站点"}},
		},
	}
	failArgs := `{"status":"failure","summary":"安全审查未通过","verification_notes":"源码走查与实测核验"}`
	b := appsdata.Build{Rejections: 1, EditsSinceAudit: 0, Diagnostics: json.RawMessage(encode(report))}
	if _, err := parseExit(failArgs, b); err == nil || !strings.Contains(err.Error(), "首次审查未通过") {
		t.Fatalf("expected repair guard on first rejection without edit, got %v", err)
	}
	b.EditsSinceAudit = 1
	if _, err := parseExit(failArgs, b); err != nil {
		t.Fatalf("expected failure allowed after edit, got %v", err)
	}
	b.EditsSinceAudit = 0
	b.Rejections = 2
	if _, err := parseExit(failArgs, b); err != nil {
		t.Fatalf("expected failure allowed on second rejection, got %v", err)
	}
}

func TestConflictingSecurityReportRetriesOnlySecurity(t *testing.T) {
	x, f := newReview(t)
	x.build.Answer = "只在本机展示"
	x.ObserveImages = passReview
	calls := 0
	x.ObserveText = func(ctx context.Context, q observation.Task) (string, error) {
		calls++
		if !strings.Contains(q.Input[0].Text(), `"answer":"只在本机展示"`) {
			t.Error("missing clarification")
		}
		if calls == 1 {
			return "[必须修复] textContent 安全，撤回此条。\nVERDICT: pass", nil
		}
		return passReview(ctx, q)
	}
	if _, err := x.audit(t.Context(), auditCall(1), nil); err != nil || f.b.SecurityReview != nil || !f.b.ContentReview.Passed() || f.b.Rejections != 0 || f.b.IncompleteReviews != 1 || f.b.AuditDigest != "" {
		t.Fatalf("invalid report counted or cached: %v", err)
	}
	x.ObserveImages = func(context.Context, observation.Task) (string, error) {
		t.Error("completed review repeated")
		return "", nil
	}
	if _, err := x.audit(t.Context(), auditCall(2), nil); err != nil || !f.b.Reviewed() || calls != 2 || f.captures != 1 || f.b.Rejections != 0 {
		t.Fatalf("retry failed: %v", err)
	}
}

func TestImprovementRequiresCompletedSecondReview(t *testing.T) {
	for _, role := range []string{contentID, securityID} {
		t.Run(role, func(t *testing.T) {
			x, f := newReview(t)
			calls := 0
			minor := func(context.Context, observation.Task) (string, error) {
				calls++
				return "[需改进] 次要说明文字换行\nVERDICT: improve", nil
			}
			if role == contentID {
				x.ObserveImages = minor
			} else {
				x.ObserveText = minor
			}
			first := runAudit(t, x, 1)
			if first.Reviews.Released || f.b.Rejections != 1 || f.b.Reviewed() {
				t.Fatal("first review released")
			}
			replay := auditCall(1)
			replay.InFlight = &rttool.Annotations{Idempotent: true}
			if out, err := x.audit(t.Context(), replay, nil); err != nil || !out.IsError || calls != 1 {
				t.Fatal("replay counted as repair")
			}
			second := runAudit(t, x, 2)
			if !second.Reviews.Released || !f.b.Reviewed() || calls != 2 || !strings.Contains(second.Hint, "允许交付") {
				t.Fatal("missing independent second review", second, calls)
			}
			if _, err := parseExit(successArgs, f.b); err != nil {
				t.Fatal(err)
			}
			it := agent.Assistant("", rttool.Call{ToolCall: llm.ToolCall{ID: "exit", Name: exit, Arguments: successArgs}})
			if v, err := x.validate(t.Context(), it); err != nil || v.Hint != "" || len(v.Structured) == 0 {
				t.Fatal(err, v)
			}
			f.b.Rejections = 0
			if f.b.Reviewed() {
				t.Fatal("release without first rejection")
			}
		})
	}
}

func TestImprovementNeverOverridesSecurityOrTimeout(t *testing.T) {
	for _, unsafe := range []string{"[必须修复] 泄露凭据\nVERDICT: block", "[必须修复] 泄露凭据\nVERDICT: improve", "VERDICT: improve", "[需改进] 缺陷\nVERDICT: pass", ""} {
		x, f := newReview(t)
		x.ObserveImages = func(context.Context, observation.Task) (string, error) {
			return "[需改进] 次要排版\nVERDICT: improve", nil
		}
		runAudit(t, x, 1)
		f.html = `<!doctype html><html lang="zh-CN"><head></head><body>修改后</body></html>`
		x.ObserveText = func(context.Context, observation.Task) (string, error) {
			if unsafe == "" {
				return "", context.DeadlineExceeded
			}
			return unsafe, nil
		}
		r := runAudit(t, x, 2)
		if r.Reviews.Released || f.b.Reviewed() || f.b.AuditDigest != "" {
			t.Fatal("unsafe release", unsafe)
		}
		if _, err := parseExit(successArgs, f.b); err == nil {
			t.Fatal("accepted unsafe exit")
		}
	}
}

func TestReviewFeedbackStartsWithImpact(t *testing.T) {
	b := appsdata.Build{ContentReview: &appsdata.ReviewRecord{ReviewResult: appsdata.ReviewResult{Status: appsdata.ReviewRejected, Issues: []string{"[必须修复] 底栏挡住返程日期。index.html:18 padding-bottom 不足。"}}}}
	got := rejectedSummary(b)
	if !strings.Contains(got, "底栏挡住返程日期") || strings.Contains(got, "index.html") || !strings.Contains(got, "未发布") {
		t.Fatal(got)
	}
}

func (f *reviewFixture) AppBuildSource(context.Context, appsdata.Brief) (dynamicdata.Source, string, dynamicdata.Definition, error) {
	return dynamicdata.Source{HTML: "<div>旧</div>", InitialState: json.RawMessage(`{"private":true}`)}, "v1", dynamicdata.Definition{}, nil
}

func TestEditReviewAndPlanningScope(t *testing.T) {
	x, _ := newReview(t)
	x.build.Brief.AppID = "existing"
	x.build.Base = "v1"
	src := dynamicdata.Source{HTML: "<div>新</div>"}
	requests, err := x.reviewRequests(t.Context(), src, "digest", nil, Report{}, &Reviews{})
	if err != nil || len(requests) != 2 {
		t.Fatal(err, len(requests))
	}
	for _, r := range requests {
		var p struct {
			Diff []change `json:"published_diff"`
		}
		if err := json.Unmarshal([]byte(r.task.Input[0].Text()), &p); err != nil || len(p.Diff) != 1 || p.Diff[0].Before != "旧" || p.Diff[0].After != "新" {
			t.Fatal(err, p)
		}
	}
	x.build.Plan = nil
	path := x.dir() + "index.html"
	if !x.allowBatch(path, "read") || x.allowBatch("apps/other/index.html", "read") {
		t.Fatal("wrong read scope")
	}
	for _, op := range []string{"write", "edit", "add", "delete", "patch"} {
		if x.allowBatch(path, op) {
			t.Fatal(op)
		}
	}
}
