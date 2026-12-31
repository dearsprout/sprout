// Package builder owns the private app construction role. The runner still
// handles model policy, lease recovery, ordering and the append-only transcript.
package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/features/apps"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

type Store interface {
	LoadAppBuild(context.Context, workdata.Work) (appsdata.Build, error)
	ReceiveAppBuildInputs(context.Context, workdata.Work, appsdata.Build) (appsdata.Build, error)
	SaveAppBuild(context.Context, workdata.Work, appsdata.Build) error
	RecentAppPages(context.Context, int) ([]appsdata.PublishedPage, error)
	AppBuildSource(context.Context, appsdata.Brief) (dynamicdata.Source, string, dynamicdata.Definition, error)
	PublishAppBuild(context.Context, workdata.Work, appsdata.Build, dynamicdata.Source, appsdata.StaticPage) (appsdata.Build, error)
}

type Service struct {
	Files    files.Service
	Assets   fs.FS
	Renderer appsdata.AuditRenderer
}

type run struct {
	Service
	*assistantdata.Role
	store Store
	build appsdata.Build
}

const (
	finalize = "app_builder.finalize_plan"
	audit    = "app_builder.audit"
	exit     = "app_builder.exit"
)

func instructions(ctx context.Context, b appsdata.Brief) string {
	names := []string{"role", "workflow", "standing-rules", "environment", "verify", "completion"}
	if b.Kind == "static" {
		names = append(names, "static-limits")
	} else if b.AppID == "" || b.UpgradeToDynamic {
		names = append(names, "dynamic-authoring")
	}
	if b.AppID != "" {
		names = append(names, "edit")
	} else {
		names = append(names, "house-style", "color-rules", "sourcing", "visual-design", "asking")
	}
	for i, id := range names {
		names[i] = promptdata.Resolve(ctx, "app-builder/"+id)
	}
	return strings.Join(names, "\n\n")
}

func (s Service) Blueprint(ctx context.Context, r *assistantdata.Role) error {
	store, ok := r.Store.(Store)
	if !ok || r.Work.DelegationRole != workdata.DelegationAppBuilder {
		return record.ErrInvalid
	}
	b, err := store.LoadAppBuild(ctx, r.Work)
	if err != nil {
		return err
	}
	x := &run{Service: s, Role: r, store: store, build: b}
	progress.Phase(ctx, x.stage())
	// Run after the audit receipt and inbox refresh, before another tool or
	// model request. A correction received during capture resets the streak.
	r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.BeforeStep, Handler: func(context.Context, hook.Payload) (hook.Decision, error) {
		if f := x.build.AuditFailure; f != nil && f.Count >= auditFailureLimit {
			return hook.Decision{}, errRepeatedAudit
		}
		if x.build.IncompleteReviews >= incompleteLimit {
			return hook.Decision{}, errReviewIncomplete
		}
		if x.build.Rejections >= reviewLimit {
			return hook.Decision{}, errReviewRejected
		}
		return hook.Decision{Verdict: hook.Next}, nil
	}})
	r.OnFailure(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		if errors.Is(e.Failure, errRepeatedAudit) {
			return hook.Decision{}, x.fail(ctx, x.build.AuditFailure.Summary, errRepeatedAudit)
		}
		if errors.Is(e.Failure, errReviewRejected) {
			return hook.Decision{}, x.fail(ctx, rejectedSummary(x.build), errReviewRejected)
		}
		if errors.Is(e.Failure, errReviewIncomplete) {
			return hook.Decision{}, x.fail(ctx, incompleteReason(x.build), errReviewIncomplete)
		}
		return hook.Decision{}, x.fail(ctx, "应用搭建中断，未发布本次修改。", e.Failure)
	})
	// After publication the runner may only replay the committed exit at
	// Stop. This preserves the reviewed summary without another inference.
	if b.Published != "" && (r.Work.Resume == nil || !r.Work.Resume.Cursor.Completed) {
		return record.ErrConflict
	}
	if !b.Ready {
		// Pin the section with the initial workspace, including its absence.
		// Clarification runs and content review share this build record.
		if r.Support != nil {
			x.build.StylePreferences = r.StylePreferences(ctx)
		}
		if err := x.seed(ctx); err != nil {
			r.Settled = true
			return x.fail(ctx, "无法准备搭建目录，请核对应用是否仍可打开且类型匹配。", err)
		}
	}
	r.Input.Model = r.Agent.Model.Ref
	r.Agent.Budget.MaxSteps = 100
	// One inference can issue several file operations before the next step.
	r.Agent.Budget.MaxToolCalls = 320
	r.Agent.Budget.MaxCorrections = 10
	r.Static(instructions(ctx, b.Brief) + r.AssistantIdentity(ctx))
	r.Agent.Dynamic = append(r.Agent.Dynamic, func(ctx context.Context, _ prompt.RenderInput) (string, error) {
		return fmt.Sprintf("阶段：%s\n工作目录：%s", x.stage(), x.dir()), nil
	})
	payload := map[string]any{"brief": b.Brief, "question": b.Question, "answer": b.Answer}
	if err := x.addStyleContext(ctx, payload); err != nil {
		return err
	}
	var quoted []string
	for _, key := range []string{"recent_styles", "style_preferences"} {
		if value, ok := payload[key]; ok {
			quoted = append(quoted, encode(value))
		}
	}
	input := agent.Text("user", encode(payload)).WithQuotedData(quoted)
	input.Retain = x.build.StylePreferences != ""
	r.Input.Input = []agent.Item{input}
	if r.Work.PreviousRunID != "" {
		r.Static(promptdata.Resolve(ctx, "app-builder/resume"))
		if r.Work.Resume == nil {
			prior, err := workdata.ResumeContext(ctx, r.Store, r.Work, b.Diagnostics)
			if err != nil {
				return err
			}
			input.Quoted = true
			r.Input.History = []agent.Item{prior, input}
			r.Input.Input = []agent.Item{agent.Text("user", r.Work.Text)}
		}
	}
	r.Agent.Registry = tool.NewRegistry()
	r.Agent.Resolver = x
	if r.Agent.Model.ImageInput {
		r.Agent.ReviewOutput = append(r.Agent.ReviewOutput, x.confirmVisualInput)
	}
	r.Agent.Sources = []agent.Inbox{x}
	r.Agent.Authorize = append(r.Agent.Authorize, func(ctx context.Context, a tool.Action) (hook.Decision, error) {
		if !r.Allowed(ctx, a.Call) || !x.available(a.Name) {
			return hook.Decision{Verdict: hook.Deny}, nil
		}
		return hook.Decision{Verdict: hook.Allow}, nil
	})
	for _, spec := range specs(b.Brief.AppID != "" || b.FromIdea && b.IdeaIcon != "") {
		t := tool.Specification(spec.name, spec.fields)
		t.Description = promptdata.Resolve(ctx, "tools/"+spec.description)
		d := tool.Definition{Tool: t, Version: digest(encode(t)), Timeout: spec.timeout,
			Annotations: tool.Annotations{Idempotent: true, ReadOnly: spec.name == "file.read"}, Advertise: func(context.Context) bool {
				if x.build.Reviewed() && !x.canPolish() {
					return spec.name == exit || (spec.name == audit && x.needsReaudit())
				}
				return x.available(spec.name)
			},
			Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
				args, err := tool.ParseArguments(spec.fields, a.Arguments)
				if err == nil {
					return x.invoke(ctx, a.Call, args)
				}
				return problem(err), nil
			}}
		if err := r.Agent.Registry.Register(d); err != nil {
			return err
		}
	}
	r.Agent.Output = &agent.OutputSpec{TerminalTool: exit, Validate: x.validate}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		var out appsdata.Exit
		if err := json.Unmarshal([]byte(e.Text), &out); err != nil {
			return hook.Decision{}, err
		}
		return hook.Decision{}, x.finish(ctx, out)
	})
	return nil
}

func encode(v any) string { raw, _ := json.Marshal(v); return string(raw) }

func problem(err error) tool.Result {
	if message := browsercontract.StartupMessage(err); message != "" {
		return tool.Result{Text: tool.ErrorResult(message), IsError: true}
	}
	return tool.Result{Text: tool.ErrorResult(err.Error()), IsError: true}
}

func (x *run) stage() string {
	if x.build.Plan == nil {
		return "规划"
	}
	if x.build.Reviewed() {
		return "提交"
	}
	if x.build.Diagnostics != nil {
		return "验证"
	}
	return "制作"
}

// Leave the draft editable for one verification pass. Writes invalidate the seal.
func (x *run) canPolish() bool {
	return x.build.ContentReview != nil && x.build.ContentReview.Status != appsdata.ReviewWaived && x.build.Rejections == 0
}

func (x *run) needsReaudit() bool {
	_, key, err := x.source()
	return err != nil || !matchesAudit(x.build, key)
}
func (x *run) available(name string) bool {
	switch name {
	case "file.read", "tool.exec", finalize, exit:
		return true
	case "file.write", "file.edit", "file.apply_patch", audit:
		return x.build.Plan != nil
	}
	return false
}

func (x *run) save(ctx context.Context, b appsdata.Build) error {
	if err := x.persist(ctx, b); err != nil {
		return err
	}
	progress.Phase(ctx, x.stage())
	return nil
}

func (x *run) persist(ctx context.Context, b appsdata.Build) error {
	if err := x.store.SaveAppBuild(ctx, x.Work, b); err != nil {
		return &agent.PersistenceError{Cause: err}
	}
	x.build = b
	return nil
}

func (x *run) invoke(ctx context.Context, c tool.Call, a tool.Arguments) (tool.Result, error) {
	if x.build.Reviewed() && !x.canPolish() && (c.Name == "file.write" || c.Name == "file.edit" || c.Name == "file.apply_patch" || c.Name == "tool.exec" || c.Name == finalize) {
		if !x.needsReaudit() {
			return problem(errors.New("当前版本已允许交付，请直接调用 app_builder.exit 提交。")), nil
		}
	}
	if !x.available(c.Name) {
		return problem(errors.New("当前阶段尚未解锁此工具")), nil
	}
	switch c.Name {
	case finalize:
		p, err := parsePlan(a, x.build)
		if err != nil {
			return problem(err), nil
		}
		b := x.build
		b.Plan = &p
		b.InvalidateAudit()
		return tool.Result{Text: "计划已保存。阶段：制作", Retain: true}, x.save(ctx, b)
	case audit:
		return x.audit(ctx, c, a)
	case "file.apply_patch", "tool.exec":
		return x.batchFiles(ctx, c, a)
	case "file.read", "file.write", "file.edit":
		return x.file(ctx, c, a)
	default:
		return problem(record.ErrInvalid), nil
	}
}

// The first source shares the work-input cursor used by dispatch and finish.
// Re-deliver the brief if the worker died between its save and the log commit.
func (x *run) Since(ctx context.Context, _ string, after int64) ([]agent.Item, int64, error) {
	if err := x.refreshBrief(ctx); err != nil || x.build.InputSeq <= after {
		return nil, after, err
	}
	item := agent.Text("user", encode(map[string]any{"updated_brief": x.build.Brief}))
	if x.Work.PreviousRunID != "" {
		item.Quoted = true
	}
	item.Retain = true
	return []agent.Item{item}, x.build.InputSeq, nil
}

func (x *run) refreshBrief(ctx context.Context) error {
	b, err := x.store.ReceiveAppBuildInputs(ctx, x.Work, x.build)
	if err != nil {
		return err
	}
	x.build = b
	progress.Phase(ctx, x.stage())
	return nil
}

func (x *run) fail(ctx context.Context, summary string, cause error) error {
	return x.Store.Finish(ctx, x.Work, encode(appsdata.Exit{Status: "failure", Summary: summary}), cause.Error())
}

func (x *run) finish(ctx context.Context, out appsdata.Exit) error {
	switch out.Status {
	case "success":
		if x.build.Published == "" {
			src, key, err := x.source()
			if err != nil || !matchesAudit(x.build, key) {
				return x.fail(ctx, "源码在审查后发生变化，未发布。", record.ErrConflict)
			}
			var page appsdata.StaticPage
			if x.build.Brief.Kind == "static" {
				id := x.build.Brief.AppID
				if id == "" {
					id = x.build.ID
				}
				page, err = apps.BuildStaticHTML(ctx, id, src.Title, src.HTML)
				if err != nil {
					return x.fail(ctx, "静态页面校验未通过。", err)
				}
			}
			b, err := x.store.PublishAppBuild(ctx, x.Work, x.build, src, page)
			if err != nil {
				return x.fail(ctx, "发布失败，请核对应用是否已经换版。", err)
			}
			x.build = b
		}
		out.AppID = x.build.Published
		out.Version = x.build.Version
	case "needs_user_input":
		b := x.build
		b.Question = &out
		if err := x.save(ctx, b); err != nil {
			return err
		}
	case "failure":
		return x.Store.Finish(ctx, x.Work, encode(out), "app_build_failed")
	default:
		return record.ErrInvalid
	}
	return x.Store.Finish(ctx, x.Work, encode(out), "")
}

// Image bytes stay outside the run log. Only the latest audit may supply
// images to the builder. A text-only model receives the visual role's notes.
func (x *run) Resolve(ctx context.Context, items []agent.Item) ([]agent.Item, error) {
	items = append([]agent.Item(nil), items...)
	// Compact only the model view. Preserve the transcript and all tool IDs.
	tools := map[string]string{}
	for _, it := range items {
		for _, c := range it.Calls() {
			tools[c.ID] = c.Name
		}
	}
	seen := map[string]bool{}
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.Role != "tool" {
			continue
		}
		id := it.CallID()
		switch tools[id] {
		case audit:
			if id != x.build.AuditCallID && x.build.AuditCallID != "" {
				it.SetText("历史检查已被后续检查取代。")
			}
		case "file.read":
			if body := it.Text(); len(body) > 512 {
				if seen[body] {
					it.SetText("相同内容见后续读取结果。")
				}
				seen[body] = true
			}
		}
	}
	remaining := 3
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		refs := it.Images
		it.Images = nil
		if len(refs) != 1 || it.Role != "tool" || tools[it.CallID()] != "file.read" || !x.Agent.Model.ImageInput || remaining == 0 {
			continue
		}
		img, err := x.Files.ResolveModelImage(ctx, x.Work.SessionID, refs[0])
		if err != nil {
			it.SetText("参考图片快照不可用，需要时重新读取。")
			continue
		}
		it.Images = []media.ModelImage{img}
		remaining--
	}
	if !x.Agent.Model.ImageInput || len(x.build.Images) == 0 {
		return items, nil
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Role == "tool" && items[i].CallID() == x.build.AuditCallID {
			imgs, err := x.images(ctx)
			if err != nil {
				return nil, err
			}
			var report Report
			if err := json.Unmarshal(x.build.Diagnostics, &report); err != nil {
				return nil, err
			}
			items[i].SetText(x.visualInput(report))
			items[i].Images = imgs
			break
		}
	}
	return items, nil
}

// A builder that reads its own images has not reviewed anything at tool
// completion. Consume the one design pass only on a successful model reply
// to a request that actually contained the current audit images.
func (x *run) confirmVisualInput(ctx context.Context, out agent.OutputReview) (hook.Decision, error) {
	next := hook.Decision{Verdict: hook.Next}
	b := x.build
	if b.DesignReviewed || b.AuditCallID == "" || (strings.TrimSpace(out.Message.Text()) == "" && len(out.Message.Calls()) == 0) {
		return next, nil
	}
	for _, item := range agent.Current(ctx).Items {
		if item.Role == "tool" && item.CallID() == b.AuditCallID && completeFrames(len(item.Images)) {
			b.DesignReviewed = true
			return next, x.save(ctx, b)
		}
	}
	return next, nil
}

func (x *run) images(ctx context.Context) ([]media.ModelImage, error) {
	imgs := make([]media.ModelImage, len(x.build.Images))
	for i, ref := range x.build.Images {
		img, err := x.Files.ResolveModelImage(ctx, x.Work.SessionID, ref)
		if err != nil {
			return nil, err
		}
		imgs[i] = img
	}
	return imgs, nil
}
