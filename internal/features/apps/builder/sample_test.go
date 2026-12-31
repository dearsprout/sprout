package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"strings"
	"testing"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type sampleRenderer struct {
	initial appsdata.PreviewSource
	sample  *appsdata.AuditSample
}

func TestAuditFailureSetPreservesValuesAcrossEdits(t *testing.T) {
	var logs bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
	b := appsdata.Build{}
	for step, tc := range []struct {
		reasons []string
		want    int
	}{
		{[]string{"横向溢出 12px", "PRIVATE 1"}, 1},
		{[]string{"PRIVATE 1", "横向溢出 12px", "PRIVATE 1"}, 2},
		{[]string{"横向溢出 13px", "PRIVATE 1"}, 1},
		{[]string{"横向溢出 13px"}, 1},
		{[]string{"横向溢出 13px"}, 2},
		{nil, 0},
		{[]string{"横向溢出 13px"}, 1},
	} {
		b.InvalidateAudit()
		var report Report
		for _, reason := range tc.reasons {
			report.addError("query", reason, "查询失败")
		}
		report.recordFailures(ctx, &b)
		count := 0
		if b.AuditFailure != nil {
			count = b.AuditFailure.Count
		}
		if count != tc.want || (report.Hint != "") != (tc.want == 2) {
			t.Fatalf("%d: %+v", step, b.AuditFailure)
		}
	}
	if strings.Contains(logs.String(), "PRIVATE") || !strings.Contains(logs.String(), `"categories":["query"],"count":2`) {
		t.Fatal(logs.String())
	}
	b.ApplyInput(1, "改为单栏")
	if b.AuditFailure != nil {
		t.Fatal("input did not clear streak")
	}
}

func TestAuditHostFailureDoesNotCount(t *testing.T) {
	f := &reviewFixture{b: appsdata.Build{ID: "build", Brief: appsdata.Brief{Kind: "static", Title: "报表"}, Plan: &appsdata.Plan{}, AuditFailure: &appsdata.AuditFailure{Digest: "original", Count: 2}}}
	x := run{Service: Service{Files: f}, Role: &assistantdata.Role{}, store: f, build: f.b}
	out, err := x.audit(t.Context(), tool.Call{Step: 3}, nil)
	if err != nil || !out.IsError || f.b.AuditFailure == nil || f.b.AuditFailure.Count != 2 || f.b.AuditFailure.Digest != "original" {
		t.Fatal(err, out.Text, f.b.AuditFailure)
	}
}

func (r *sampleRenderer) RenderAppAudit(_ context.Context, src appsdata.PreviewSource, sample *appsdata.AuditSample) ([]appsdata.Frame, error) {
	r.initial, r.sample = src, sample
	frames := make([]appsdata.Frame, 6)
	for i := range frames {
		frames[i].Settled = true
	}
	return frames, nil
}

func TestAuditSampleQueryIsReadOnlyAndIndependent(t *testing.T) {
	ctx := t.Context()
	src := dynamicdata.Source{Title: "统计", HTML: `<!doctype html><html><head></head><body>统计</body></html>`, InitialState: json.RawMessage(`{"n":4}`),
		Program: `return {queries:{read:({state})=>state.n,check:({state})=>{if(state.n<0)throw Error('invalid');return true}},actions:{add:({state})=>({state,data:null})}}`}
	renderer := &sampleRenderer{}
	report, err := auditApp(ctx, renderer, "dynamic", src, "", tool.Arguments{"sample_state": json.RawMessage(`{"n":37}`)})
	if err != nil || len(report.Errors) > 0 || renderer.sample == nil || renderer.sample.Script != "" || !strings.Contains(string(report.Queries["read"]), `"data":4`) {
		t.Fatalf("%v %+v", err, report)
	}
	for _, check := range []struct {
		query appsdata.PreviewQuery
		want  string
	}{{renderer.sample.Query, "37"}, {renderer.initial.Query, "4"}} {
		got, err := check.query(ctx, "read", nil)
		if err != nil || !strings.Contains(string(got), `"data":`+check.want) {
			t.Fatalf("state: %s %v", got, err)
		}
		if _, err := check.query(ctx, "add", nil); err == nil {
			t.Fatal("audit allowed a write")
		}
	}
	if string(src.InitialState) != `{"n":4}` || strings.Contains(encode(report), "37") {
		t.Fatal("sample data leaked")
	}
	report, err = auditApp(ctx, renderer, "dynamic", src, "", tool.Arguments{"sample_state": json.RawMessage(`{"n":-1}`)})
	if err != nil || !strings.Contains(strings.Join(report.Errors, " "), "sample_state check") {
		t.Fatalf("sample query error not reported: %v %v", err, report.Errors)
	}
}

func TestAuditBrokenProgramStillCapturesSample(t *testing.T) {
	x, f := newReview(t)
	x.build.Brief.Kind = "dynamic"
	// The fixture returns HTML for all three files, including server.js.
	x.ObserveImages = func(context.Context, observation.Task) (string, error) {
		t.Error("observed broken program")
		return "", nil
	}
	x.ObserveText = x.ObserveImages
	out, err := x.audit(t.Context(), auditCall(1), tool.Arguments{"sample_state": json.RawMessage(`{}`)})
	var report Report
	if err != nil || !out.IsError || json.Unmarshal([]byte(out.Text), &report) != nil ||
		len(out.Images) != 6 || report.Reviews != nil || !strings.Contains(out.Text, "sample_state") ||
		f.b.AuditFailure == nil || f.b.AuditFailure.Count != 1 || f.b.Rejections != 0 || f.b.IncompleteReviews != 0 {
		t.Fatal(err, out.Text)
	}
}

func TestAuditSampleArguments(t *testing.T) {
	var fields []tool.Field
	for _, spec := range specs(false) {
		if spec.name == audit {
			fields = spec.fields
		}
	}
	for _, input := range []string{`{}`, `{"sample_state":{}}`, `{"sample_script":"document.querySelector('button').click()"}`} {
		if _, err := tool.ParseArguments(fields, input); err != nil {
			t.Fatal(err)
		}
	}
	for _, input := range []string{`{"sample_state":[]}`, `{"sample_state":null}`, `{"sample_script":{}}`, `{"sample_script":"` + strings.Repeat("x", dynamicdata.MaxProgram+1) + `"}`, `{"sample_state":{"x":"` + strings.Repeat("x", dynamicdata.MaxState) + `"}}`} {
		if _, err := tool.ParseArguments(fields, input); err == nil {
			t.Fatal("accepted invalid sample")
		}
	}
	for _, tc := range []struct{ kind, input, want string }{
		{"static", `{"sample_state":{}}`, "sample_state"},
		{"dynamic", `{"sample_script":"x()"}`, "sample_script"},
		{"static", `{"sample_script":"   "}`, "sample_script"},
		{"dynamic", `{"sample_state":{},"sample_script":"x()"}`, "sample_script"},
	} {
		args, err := tool.ParseArguments(fields, tc.input)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := auditApp(t.Context(), rendered{}, tc.kind, dynamicdata.Source{}, "", args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("accepted %s: %v", tc.input, err)
		}
	}
}

type failedAudit struct{ *reviewFixture }

func (r failedAudit) RenderAppAudit(ctx context.Context, src appsdata.PreviewSource, sample *appsdata.AuditSample) ([]appsdata.Frame, error) {
	frames, err := r.reviewFixture.RenderAppAudit(ctx, src, sample)
	frames[0].Small, frames[0].Contrast = []string{"button"}, []string{"label"}
	frames[1].Width, frames[1].Height, frames[1].Theme = 390, 844, "dark"
	frames[1].Settled, frames[1].SettleError = false, "字体未加载完成"
	frames[2].Overflow, frames[2].Obscured = 12, []string{"div#bar fixed top"}
	frames[3].Blank, frames[3].Errors = true, []string{"ReferenceError: draw is not defined"}
	frames[4].Obscured = []string{"div#footer sticky bottom"}
	frames[5].Settled, frames[5].SettleError = false, "1 个查询未返回"
	return frames, err
}

func TestAuditReportsBlockingReasonsAndWithholdsDigest(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := &reviewFixture{png: buf.Bytes(), b: appsdata.Build{ID: "build", Ready: true, Brief: appsdata.Brief{Kind: "static", Title: "报表"}, Plan: &appsdata.Plan{}, AuditDigest: "old"}}
	x := run{Service: Service{Files: f, Renderer: failedAudit{f}}, Role: &assistantdata.Role{}, store: f, build: f.b}
	x.Agent.Model.ImageInput = true
	out, err := x.audit(t.Context(), tool.Call{ToolCall: llm.ToolCall{ID: "call"}}, tool.Arguments{"sample_script": json.RawMessage(`"draw()"`)})
	var report Report
	if err != nil || !out.IsError || json.Unmarshal([]byte(out.Text), &report) != nil || len(report.Errors) != 3 || report.Frames[2].Overflow != 12 || len(report.Frames[4].Obscured) != 1 || f.b.AuditDigest != "" || len(f.b.Images) != 6 {
		t.Fatalf("audit: %v %s", err, out.Text)
	}
	for _, want := range []string{"initial 390×844 dark 字体未加载完成", "首屏没有可见内容", "draw is not defined", "sample 390×1420 dark 1 个查询未返回"} {
		if !strings.Contains(strings.Join(report.Errors, "\n"), want) {
			t.Errorf("missing %q in %v", want, report.Errors)
		}
	}
	if _, err := parseExit(`{"status":"success","summary":"完成","verification_notes":"已核对"}`, f.b); err == nil {
		t.Fatal("allowed success after failed audit")
	}

	// Even a text-only builder skips all observations when checks fail.
	// The receipt keeps the screenshot references across a restart.
	x.Agent.Model.ImageInput = false
	x.ObserveImages = func(context.Context, observation.Task) (string, error) {
		t.Error("unexpected observation on blocked report")
		return "", context.DeadlineExceeded
	}
	x.ObserveText = x.ObserveImages
	call := tool.Call{ToolCall: llm.ToolCall{ID: "second"}, Step: 2}
	args := tool.Arguments{"sample_script": json.RawMessage(`"draw()"`)}
	out, err = x.audit(t.Context(), call, args)
	if err != nil || !out.IsError || len(out.Images) != 6 || !strings.Contains(out.Text, "没有新依据") {
		t.Fatalf("missing blocked audit: %v %s", err, out.Text)
	}
	call.InFlight = &tool.Annotations{Idempotent: true}
	replay, err := x.audit(t.Context(), call, args)
	if err != nil || !replay.IsError || replay.Text != out.Text || len(replay.Images) != 6 || f.captures != 2 || f.b.AuditFailure.Count != 2 {
		t.Fatal("changed audit receipt on replay", err, f.captures, f.b.AuditFailure)
	}
}

func TestDesignReviewOnceAcrossFailedObservationAndRestart(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := &reviewFixture{png: buf.Bytes(), b: appsdata.Build{ID: "build", Ready: true, Brief: appsdata.Brief{Kind: "static", Title: "报表"}, Plan: &appsdata.Plan{Design: map[string]string{"hero": "本月支出"}}}}
	ctx := t.Context()
	for attempt := range 3 {
		var restored appsdata.Build
		if err := json.Unmarshal([]byte(encode(f.b)), &restored); err != nil {
			t.Fatal(err)
		}
		restored.InvalidateAudit()
		if len(restored.Images) != 0 || restored.AuditCallID != "" || restored.AuditDigest != "" {
			t.Fatal("old audit survived")
		}
		x := run{Service: Service{Files: f, Renderer: f}, Role: &assistantdata.Role{}, store: f, build: restored}
		x.ObserveText = passReview
		x.ObserveImages = func(ctx context.Context, task observation.Task) (string, error) {
			if !strings.Contains(task.Input[0].Text(), `"design_review":`) {
				return passReview(ctx, task)
			}
			item := task.Input[0]
			var in visualInput
			if err := json.Unmarshal([]byte(item.Text()), &in); err != nil {
				t.Error(err)
			}
			if !item.Quoted || len(item.Images) != 6 || len(in.Frames) != 6 || in.Frames[5].State != "sample" || in.Frames[5].Height != 1420 || in.Plan.Design["hero"] != "本月支出" || !strings.Contains(item.Text(), `"design_review":`) || in.DesignReview != (attempt < 2) {
				t.Errorf("attempt %d: %s", attempt, item.Text())
			}
			if attempt == 0 {
				return "  ", nil
			}
			return "设计差距：标题层次不足", nil
		}
		out, err := x.audit(ctx, tool.Call{ToolCall: llm.ToolCall{ID: "call"}}, tool.Arguments{"sample_script": json.RawMessage(`"document.title='sample-only'"`)})
		if attempt == 0 {
			if err != nil || f.b.DesignReviewed || !f.b.Reviewed() {
				t.Fatal("failed review consumed design pass")
			}
			continue
		}
		if err != nil || out.IsError || !f.b.DesignReviewed || f.b.AuditDigest == "" || len(out.Images) != 6 || f.b.Rejections != 0 || strings.Contains(out.Text, "设计差距") != (attempt == 1) || strings.Contains(out.Text, "sample-only") {
			t.Fatalf("audit %v %s", err, out.Text)
		}
	}
}

type unavailableRenderer struct{ err error }

func (r unavailableRenderer) RenderAppAudit(context.Context, appsdata.PreviewSource, *appsdata.AuditSample) ([]appsdata.Frame, error) {
	return nil, fmt.Errorf("initial 390×844 light: %w", r.err)
}

func TestAuditBrowserStartupGuidance(t *testing.T) {
	for _, failure := range []*browser.StartupError{browser.UnavailableError(nil), {Reason: "浏览器启动失败。", Repair: "仅给助理的修复命令"}} {
		f := &reviewFixture{b: appsdata.Build{ID: "build", Brief: appsdata.Brief{Kind: "static", Title: "报表"}, Plan: &appsdata.Plan{}}}
		x := run{Service: Service{Files: f, Renderer: unavailableRenderer{failure}}, Role: &assistantdata.Role{}, store: f, build: f.b}
		out, err := x.audit(t.Context(), tool.Call{Step: 3}, nil)
		if err != nil || !out.IsError || out.Text != tool.ErrorResult(failure.Reason+failure.Repair) || f.b.AuditFailure != nil {
			t.Fatal(err, out.Text, f.b.AuditFailure)
		}
	}
}
