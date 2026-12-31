package builder

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	role "github.com/dearsprout/sprout/internal/features/roles"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type roleStore interface {
	assistantdata.Store
	Store
}

type budgetStore struct{ roleStore }

func (budgetStore) RecentAppPages(context.Context, int) ([]appsdata.PublishedPage, error) {
	return nil, nil
}

func (budgetStore) LoadAppBuild(context.Context, workdata.Work) (appsdata.Build, error) {
	return appsdata.Build{ID: "build", Ready: true, Brief: appsdata.Brief{Kind: "dynamic"}}, nil
}

func (budgetStore) ReceiveAppBuildInputs(_ context.Context, _ workdata.Work, b appsdata.Build) (appsdata.Build, error) {
	return b, nil
}

func (budgetStore) SaveAppBuild(context.Context, workdata.Work, appsdata.Build) error { return nil }
func (budgetStore) Finish(context.Context, workdata.Work, string, string) error       { return nil }

func TestBuilderReceivesOnlyAssistantNameOutsideReviews(t *testing.T) {
	ctx := t.Context()
	docs := identity.NewDocuments(t.TempDir())
	for id, text := range map[persona.PersonaDocumentID]string{
		persona.IdentityDocument: "---\nname: 青芽\ncharacter: PRIVATE性格\n---\nPRIVATE正文",
		persona.SoulDocument:     "PRIVATE使用橙色",
		persona.UserDocument:     "PRIVATE用户资料",
		persona.MemoryDocument:   "PRIVATE记忆",
		persona.AgentsDocument:   "PRIVATE约定",
	} {
		if _, err := docs.SavePersonaDocument(id, text, "missing"); err != nil {
			t.Fatal(err)
		}
	}
	x, _ := newReview(t)
	x.Work.Kind = "subagent"
	x.Agent.Model.ImageInput = false
	role.Bind(x.Role, docs)
	if err := x.Service.Blueprint(ctx, x.Role); err != nil {
		t.Fatal(err)
	}
	if got := x.Agent.Prompts[0].Body; got != instructions(ctx, x.build.Brief)+"\n<identity_profile>\n{\"name\":\"青芽\"}\n</identity_profile>\n" {
		t.Fatal("builder identity must contain only the assistant name")
	}
	requests, err := x.reviewRequests(ctx, dynamicdata.Source{}, "source", nil, Report{}, &Reviews{}, nil)
	if err != nil || len(requests) != 3 {
		t.Fatalf("review requests: %d, %v", len(requests), err)
	}
	for _, req := range requests {
		if data := req.task.Prompt + req.task.Input[0].Text(); strings.Contains(data, "青芽") || strings.Contains(data, "PRIVATE") {
			t.Errorf("assistant identity reached %s", req.id)
		}
	}
}

func TestBuilderCanExitOnStep100WithMultipleCallsPerStep(t *testing.T) {
	ctx := t.Context()
	r := assistantdata.Role{
		Store:   budgetStore{},
		Allowed: func(context.Context, tool.Call) bool { return true },
		Agent:   agent.Agent{ID: workdata.DelegationAppBuilder, Model: agent.Model{Ref: "test/model"}, Tools: []string{"*"}},
		Input:   agent.RunInput{RunID: "build"},
	}
	r.Work.DelegationRole = workdata.DelegationAppBuilder
	s := Service{Files: &testFiles{}, Assets: fstest.MapFS{"SKILL.md": {Data: []byte("reference")}}}
	if err := s.Blueprint(ctx, &r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.Input.Input[0].Text(), "recent_styles") || len(r.Input.Input[0].QuotedData) != 0 {
		t.Fatal("unexpected style context without published pages")
	}
	if b := r.Agent.Budget; b.MaxSteps != 100 || b.MaxToolCalls != 320 {
		t.Fatalf("unexpected builder budget: %+v", b)
	}

	// Use 319 reads in 99 steps, leaving one step and one call for exit.
	script := &llmtest.Script{}
	remaining := 319
	for stepsLeft := 99; stepsLeft > 0; stepsLeft-- {
		calls := make([]llm.ToolCall, remaining/stepsLeft)
		remaining -= len(calls)
		for i := range calls {
			calls[i] = llm.ToolCall{ID: fmt.Sprintf("read-%d-%d", stepsLeft, i), Name: "file.read", Arguments: `{"path":"extensions/skills/sprout-app-building/SKILL.md"}`}
		}
		script.Replies = append(script.Replies, llmtest.Reply{Response: llm.Response{Message: llm.Assistant("", calls...)}})
	}
	last := llm.ToolCall{ID: "exit", Name: exit, Arguments: `{"status":"needs_user_input","question":"哪一种？","options":["公开","个人"],"summary":"请确认","verification_notes":"用途不明"}`}
	script.Replies = append(script.Replies, llmtest.Reply{Response: llm.Response{Message: llm.Assistant("", last)}})
	log := &agent.MemoryLog{}
	result, err := runtimetest.New(script, log).Run(ctx, &r.Agent, r.Input, nil)
	if err != nil || result.Status != "completed" {
		t.Fatalf("builder stopped after %d requests: %s, %v", len(script.Requests), result.Status, err)
	}
	reads := 0
	for _, item := range result.Items {
		if item.Role == "tool" && item.Text() == "reference" {
			reads++
		}
	}
	cp, _, _, err := log.Load(ctx, r.Input.RunID)
	if err != nil || cp.Steps != 100 || cp.ToolCalls != 320 || reads != 319 {
		t.Fatalf("steps=%d calls=%d successful reads=%d err=%v", cp.Steps, cp.ToolCalls, reads, err)
	}
}

func TestStagesAndPlan(t *testing.T) {
	x := run{}
	if x.stage() != "规划" || x.available("file.edit") || x.available("file.write") || x.available(audit) || !x.available("tool.exec") || x.available("file.apply_patch") || !x.available("file.read") || !x.available(finalize) || x.available("process.exec") {
		t.Fatal("invalid planning tools")
	}
	args := tool.Arguments{"data_plan": json.RawMessage(`{"records":"笔记","queries":"读取","actions":"追加","source":"输入"}`), "design_brief": json.RawMessage(`{"scene":"通勤途中速记","identity":"袖珍手账","palette":"墨绿标题、米色底","typography":"衬线标题","hero":"今日笔记","layout":"单列","motion":"无"}`)}
	for _, name := range []string{"", "unknown", "books.png", "../books"} {
		if name != "" {
			args["icon"], _ = json.Marshal(name)
		}
		if _, err := parsePlan(args, x.build); err == nil {
			t.Fatalf("accepted new icon %q", name)
		}
	}
	edit := appsdata.Build{Brief: appsdata.Brief{AppID: "existing"}}
	if _, err := parsePlan(args, edit); err == nil {
		t.Fatal("accepted invalid replacement")
	}
	delete(args, "icon")
	if p, err := parsePlan(args, edit); err != nil || p.Icon != "" {
		t.Fatalf("edit must inherit: %+v %v", p, err)
	}
	fromIdea := appsdata.Build{FromIdea: true, IdeaIcon: "inbox_tray"}
	if p, err := parsePlan(args, fromIdea); err != nil || p.Icon != "inbox_tray" {
		t.Fatalf("missing inherited icon: %+v %v", p, err)
	}
	args["icon"] = json.RawMessage(`"books"`)
	if p, err := parsePlan(args, fromIdea); err != nil || p.Icon != "books" {
		t.Fatalf("builder override ignored: %+v %v", p, err)
	}
	plan, err := parsePlan(args, x.build)
	if plan.Icon != "books" {
		t.Fatal(plan.Icon)
	}
	if err != nil {
		t.Fatal(err)
	}
	idea := appsdata.Build{FromIdea: true, Brief: appsdata.Brief{Kind: "dynamic", Materials: "workspace/private.txt"}}
	args["capabilities"] = json.RawMessage(`[{"action":"update","uses":["search"]}]`)
	if _, err := parsePlan(args, idea); err == nil {
		t.Fatal("accepted capability from a prepared idea")
	}
	granted, err := parsePlan(args, edit)
	if err != nil || len(granted.Capabilities) != 1 {
		t.Fatal(granted, err)
	}
	edit.Defaults.Capabilities = granted.Capabilities
	delete(args, "capabilities")
	if p, err := parsePlan(args, edit); err != nil || len(p.Capabilities) != 1 {
		t.Fatal("omission lost grant", p, err)
	}
	args["capabilities"] = json.RawMessage(`[]`)
	if p, err := parsePlan(args, edit); err != nil || len(p.Capabilities) != 0 {
		t.Fatal("cannot revoke", p, err)
	}
	args["capabilities"] = json.RawMessage(`[{"action":"start","uses":["task"],"expects_action":"finish"}]`)
	if p, err := parsePlan(args, edit); err != nil || len(p.Capabilities) != 1 || p.Capabilities[0].ExpectsAction != "finish" {
		t.Fatal("missing callback", p, err)
	}
	delete(args, "capabilities")
	isolated := run{Service: Service{Files: &testFiles{}}, build: idea}
	result, err := isolated.file(t.Context(), tool.Call{ToolCall: llm.ToolCall{Name: "file.read"}}, tool.Arguments{"path": json.RawMessage(`"workspace/private.txt"`)})
	if err != nil || !result.IsError {
		t.Fatal("prepared material granted file access")
	}
	if !slices.Equal(designKeys, []string{"scene", "identity", "palette", "typography", "hero", "layout", "motion"}) {
		t.Fatal("unexpected design brief schema", designKeys)
	}
	for _, key := range designKeys {
		invalid := maps.Clone(plan.Design)
		invalid[key] = " \t "
		args["design_brief"] = json.RawMessage(encode(invalid))
		if _, err := parsePlan(args, x.build); err == nil {
			t.Fatal("accepted blank", key)
		}
		delete(invalid, key)
		args["design_brief"] = json.RawMessage(encode(invalid))
		if _, err := parsePlan(args, x.build); err != nil {
			t.Fatal("rejected partial design", key, err)
		}
	}
	delete(args, "design_brief")
	if _, err := parsePlan(args, x.build); err != nil {
		t.Fatal(err)
	}
	extra := maps.Clone(plan.Design)
	extra["direction"] = "旧字段"
	args["design_brief"] = json.RawMessage(encode(extra))
	if _, err := parsePlan(args, x.build); err == nil {
		t.Fatal("accepted extra design field")
	}
	x.build.Plan = &plan
	if x.stage() != "制作" || !x.available("file.edit") || !x.available("file.write") || !x.available(audit) {
		t.Fatal("missing production tools")
	}
	x.build.Diagnostics = json.RawMessage("{}")
	if x.stage() != "验证" {
		t.Fatal("missing verification stage")
	}
	x.build.AuditDigest = "point"
	x.build.ContentReview = passedRecord()
	x.build.SecurityReview = passedRecord()
	if x.stage() != "提交" {
		t.Fatal("missing submission stage")
	}
	x.build.InvalidateAudit()
	if x.stage() != "制作" || x.build.AuditDigest != "" {
		t.Fatal("failed to invalidate")
	}
}

func TestQuestionIsSingleUse(t *testing.T) {
	raw := `{"status":"needs_user_input","question":"哪一种？","options":["公开","个人"],"summary":"请确认","verification_notes":"用途不明"}`
	question, err := parseExit(raw, appsdata.Build{})
	if err != nil {
		t.Fatal(err)
	}
	for _, build := range []appsdata.Build{{Question: &question}, {Answer: "个人"}, {Brief: appsdata.Brief{AppID: "existing"}}} {
		if _, err := parseExit(raw, build); err == nil {
			t.Fatal("question on edit or second question accepted")
		}
	}
	if _, err := parseExit(strings.Replace(raw, "个人", "公开", 1), appsdata.Build{}); err == nil {
		t.Fatal("duplicate option")
	}
}

type testFiles struct {
	files.Service
	modified int64
}

func (f *testFiles) Paths() files.Paths { return files.Paths{AssistantHome: "/test/assistant"} }
func (f *testFiles) Read(files.ReadRequest) (files.ReadResult, error) {
	v := "<html><head></head></html>"
	return files.ReadResult{Text: &v, EOF: true}, nil
}

func (f *testFiles) Stat(string) (files.Entry, error) {
	return files.Entry{ModifiedNS: f.modified}, nil
}

func passedRecord() *appsdata.ReviewRecord {
	return &appsdata.ReviewRecord{ReviewResult: verdict("VERDICT: pass"), InputDigest: "reviewed", SourceDigest: "draft"}
}

func TestSuccessRequiresFreshAuditAndUnambiguousReview(t *testing.T) {
	const raw = `{"status":"success","summary":"完成","verification_notes":"已核对"}`
	f := &testFiles{}
	x := run{Service: Service{Files: f}, store: budgetStore{}, Role: &assistantdata.Role{Allowed: func(context.Context, tool.Call) bool { return true }}}
	x.build.Brief.Kind = "static"
	x.build.Images = make([]media.ModelImage, 4)
	if _, err := parseExit(raw, x.build); err == nil || !strings.Contains(err.Error(), "尚未提交计划") {
		t.Fatal("success without plan")
	}
	x.build.Plan = &appsdata.Plan{}
	if _, err := parseExit(raw, x.build); err == nil || !strings.Contains(err.Error(), "源码、计划或简报") {
		t.Fatal("success without audit")
	}
	x.build.Diagnostics = json.RawMessage(encode(Report{Errors: []string{"首屏没有可见内容", "横向溢出 12px", strings.Repeat("错", 5000)}}))
	if _, err := parseExit(raw, x.build); err == nil || !strings.Contains(err.Error(), "- 首屏没有可见内容\n- 横向溢出 12px") || strings.Contains(err.Error(), "计划") || len([]rune(err.Error())) > 250 {
		t.Fatalf("missing or unbounded audit errors: %v", err)
	}
	_, hash, err := x.source()
	if err != nil {
		t.Fatal(err)
	}
	x.build.AuditDigest = hash
	x.build.Diagnostics = json.RawMessage(`{"frames":[{},{},{},{},{},{}]}`)
	if _, err := parseExit(raw, x.build); err == nil || !strings.Contains(err.Error(), "截图不完整") {
		t.Fatal("accepted missing sample images")
	}
	x.build.Diagnostics = json.RawMessage(`{"frames":[{},{},{},{}]}`)
	if _, err := parseExit(raw, x.build); err == nil {
		t.Fatal("digest alone authorized publication")
	}
	x.build.ContentReview, x.build.SecurityReview = passedRecord(), passedRecord()
	x.build.Diagnostics = json.RawMessage(encode(Report{Frames: make([]appsdata.Frame, 4), Reviews: &Reviews{Content: x.build.ContentReview.ReviewResult, Security: x.build.SecurityReview.ReviewResult}}))
	x.build.AuditDigest = passDigest(x.build, hash)
	if _, err := parseExit(raw, x.build); err != nil {
		t.Fatal(err)
	}
	f.modified++
	v, err := x.validate(t.Context(), agent.Assistant("", tool.Call{ToolCall: llm.ToolCall{ID: "exit", Name: exit, Arguments: raw}}))
	if err != nil || v.Hint != "文件已有变化，必须重新 audit" {
		t.Fatalf("stale accepted %+v %v", v, err)
	}
	for _, result := range []string{"", "VERDICT: pass\nVERDICT: pass", "[必须修复]  \nVERDICT: block", "[必须修复] 缺图\nVERDICT: pass", "VERDICT: block"} {
		if verdict(result).Status != appsdata.ReviewIncomplete {
			t.Fatal(result)
		}
	}
	veto := verdict("[建议] 间距\n[必须修复] 缺图\nVERDICT: block")
	if veto.Status != appsdata.ReviewRejected || !slices.Equal(veto.Issues, []string{"[建议] 间距", "[必须修复] 缺图"}) {
		t.Fatal(veto)
	}
	if verdict("无问题。\nVERDICT: pass").Status != appsdata.ReviewPassed {
		t.Fatal("rejected pass")
	}
}

type rendered struct{}

func (rendered) RenderAppAudit(ctx context.Context, src appsdata.PreviewSource, sample *appsdata.AuditSample) ([]appsdata.Frame, error) {
	frames := make([]appsdata.Frame, 4)
	for i := range frames {
		frames[i].Settled = true
	}
	return frames, nil
}

func TestAuditRejectsUnknownAndOversizedIllustrations(t *testing.T) {
	for _, kind := range []string{"static", "dynamic"} {
		for want, body := range map[string]string{
			"missing_art": `<img src='sprout-icon:missing_art'>`,
			"插图过多":        strings.Repeat(`<img src="sprout-icon:metro">`, 80),
		} {
			report, err := Audit(t.Context(), rendered{}, kind, dynamicdata.Source{HTML: body})
			if err == nil || !strings.Contains(err.Error(), want) || len(report.Frames) != 0 {
				t.Fatalf("%s: wanted %q before rendering, got %v", kind, want, err)
			}
		}
	}
}

func TestStyleExtractionOmitsPageData(t *testing.T) {
	page := appsdata.PublishedPage{Title: "书单", HTML: `
		<style>body{--seed:tomato; /* --paper: #cff; */ --paper: url(private)}</style>
		<body style="--seed: oklch(65% 0.1 235)">
		<main class="sp-stack is-mono sp-page"></main>
		<script>const x = "<style>body {--paper:#400}</style>";</script>
		<div class="is-round" style="--seed:#000">不传正文</div></body>`}
	if got := extractStyle(page); got != (pageStyle{Title: "书单", Seed: "oklch(65% 0.1 235)", Font: "is-mono"}) {
		t.Fatal(got)
	}
}

func TestAuditReportsSyntaxAndRunsAllQueriesAgainstState(t *testing.T) {
	src := dynamicdata.Source{Title: "测试", HTML: `<!doctype html><html lang="zh-CN"><head></head><body><script>await f()</script></body></html>`, InitialState: json.RawMessage(`{"n":4}`), Program: `return {queries:{first:({state})=>state.n,second:({state})=>state.n+1},actions:{add:({state})=>({state,data:null})}}`}
	r, err := Audit(t.Context(), rendered{}, "dynamic", src)
	if err != nil || len(r.Frames) != 4 || len(r.Queries) != 2 || !strings.Contains(string(r.Queries["second"]), `"data":5`) || !strings.Contains(strings.Join(r.Errors, " "), "script #1") {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestBuilderDirectoriesAndPassedDraft(t *testing.T) {
	x, f := newReview(t)
	x.Assets = fstest.MapFS{"templates/base/index.html": {}, "references/style.md": {}}
	for path, want := range map[string]string{"": "references/\ntemplates/", "templates/": "base/", "references": "style.md"} {
		raw, _ := json.Marshal("extensions/skills/sprout-app-building/" + path)
		c := tool.Call{}
		c.Name = "file.read"
		out, err := x.file(t.Context(), c, tool.Arguments{"path": raw})
		if err != nil || out.Text != want {
			t.Fatal(path, out.Text, err)
		}
	}
	runAudit(t, x, 1)
	if !x.build.Reviewed() || x.needsReaudit() {
		t.Fatal("not ready to submit")
	}
	c := tool.Call{}
	c.Name = "file.edit"
	out, err := x.invoke(t.Context(), c, nil)
	if err != nil || !out.IsError || !x.build.Reviewed() {
		t.Fatal(out, err)
	}
	f.html = "<html><body>changed</body></html>"
	if !x.needsReaudit() {
		t.Fatal("stale result")
	}
	x.build.Resume("换个主题")
	if x.build.Reviewed() || !x.available("file.edit") {
		t.Fatal("resume blocked")
	}
}

func TestCompactBuilderReads(t *testing.T) {
	x, _ := newReview(t)
	body := strings.Repeat("a", 600)
	var items []agent.Item
	for _, id := range []string{"one", "two"} {
		c := tool.Call{}
		c.Name = "file.read"
		c.ID = id
		items = append(items, agent.Assistant("", c), agent.ToolResult(id, 1, "", body))
	}
	got, err := x.Resolve(t.Context(), items)
	if err != nil || got[1].Text() == body || got[3].Text() != body || items[1].Text() != body || got[1].CallID() != "one" {
		t.Fatal("compaction changed original or lost current read", err)
	}
}

type staticReadFiles struct{ testFiles }

func (*staticReadFiles) ModelFileReceipt(files.ModelFileRequest) (string, bool, error) {
	return "", false, nil
}
func (*staticReadFiles) ReadForModel(_ context.Context, _, p string, _, _ int64) (string, error) {
	if p != "apps/task" {
		return "", fmt.Errorf("unexpected read %s", p)
	}
	return "index.html", nil
}
func (*staticReadFiles) SnapshotText(_ context.Context, _, p string) (files.Document, error) {
	if p != "apps/task/index.html" {
		return files.Document{}, fmt.Errorf("unexpected snapshot %s", p)
	}
	return files.Document{Text: "page", Exists: true}, nil
}
func (*staticReadFiles) CommitText(_ context.Context, _ files.ModelFileRequest, docs map[string]*files.Document, _ string) error {
	if len(docs) != 1 || docs["apps/task/index.html"] == nil || docs["apps/task/index.html"].Dirty {
		return fmt.Errorf("unexpected commit")
	}
	return nil
}
func TestStaticMissingReads(t *testing.T) {
	x, _ := newReview(t)
	x.Files = &staticReadFiles{}
	x.build.ID = "task"
	x.build.Brief.Kind = "static"
	for _, path := range []string{"server.js", "apps/task/state.json"} {
		r, err := x.file(t.Context(), tool.Call{ToolCall: llm.ToolCall{Name: "file.read"}}, tool.Arguments{"path": json.RawMessage(encode(path))})
		if err != nil || r.IsError || !strings.Contains(r.Text, "不存在") {
			t.Fatal(r, err)
		}
	}
	run := func(code string) (string, error) {
		batch := files.Batch{Service: x.Files, Request: files.ModelFileRequest{Mode: "tool.exec", Content: code}, Resolve: x.resolvePath, Allow: x.allowBatch, ReadExtra: x.readExtra}
		return batch.Run(t.Context())
	}
	for _, code := range []string{
		`const out={}; for(const f of ["index.html","server.js","state.json"]){try{const r=await tools.file.read({path:f});out[f]=r.text.length}catch(e){out[f]="MISSING"}} const ls=await tools.file.read({path:"."});return {out,ls:ls.text.slice(0,2000)}`,
		`return Promise.all(["index.html","server.js","state.json"].map(path=>tools.file.read({path})))`,
	} {
		result, err := run(code)
		if err != nil || !strings.Contains(result, `"missing":["server.js","state.json"]`) || !strings.Contains(result, "index.html") {
			t.Fatal(result, err)
		}
	}
	for _, code := range []string{`await tools.file.write({path:"server.js",content:"x"})`, `await tools.file.read({path:"apps/other/state.json"})`} {
		if result, err := run(code); err == nil || result != "" {
			t.Fatal(result, err)
		}
	}
}
