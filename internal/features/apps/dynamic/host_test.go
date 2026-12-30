package dynamic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	d "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

func TestAppInferenceIsolatedSchemaRetry(t *testing.T) {
	const options = `{"prompt":"只整理输入","input":{"text":"fixture material"},"schema":{"type":"object","required":["count"],"properties":{"count":{"type":"integer"}}}}`
	for _, good := range []bool{true, false} {
		reply := func(s string) llmtest.Reply { return llmtest.Reply{Response: llm.Response{Message: llm.Assistant(s)}} }
		last := "{}"
		if good {
			last = "\x60\x60\x60json\n{\"count\":4}\n\x60\x60\x60"
		}
		script := &llmtest.Script{Replies: []llmtest.Reply{reply(`{"count":"four"}`), reply(last)}}
		runner := runtimetest.New(script, nil)
		var logs bytes.Buffer
		host := Services{Background: agent.Agent{ID: "app_inference", Model: agent.Model{Ref: "test/background"}}, Run: runner.Run, Log: slog.New(slog.NewJSONHandler(&logs, nil))}
		req := d.Request{Kind: "inference", Value: "计数", Options: json.RawMessage(options)}
		out, err := host.Invoke(t.Context(), "s", "k", req)
		if err != nil || len(script.Requests) != 2 || good && !bytes.Contains(out, []byte(`"count":4`)) || !good && !bytes.Contains(out, []byte(`"code":"invalid"`)) {
			t.Fatalf("schema result %s, %v, requests %d", out, err, len(script.Requests))
		}
		for i, q := range script.Requests {
			if q.Model != "test/background" || len(q.Tools) != 0 || len(q.Messages) != 1 || q.System != "" || !strings.Contains(q.Messages[0].Text(), "fixture material") || strings.Contains(q.Messages[0].Text(), "validation_error") != (i == 1) {
				t.Fatalf("inference isolation failed, attempt %d", i)
			}
		}
		if strings.Contains(logs.String(), "fixture material") || strings.Contains(logs.String(), "计数") {
			t.Fatal("logged content")
		}
	}
}

func TestAppPublicResponses(t *testing.T) {
	observed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	read := 0
	host := Services{Search: web.SearchFunc(func(_ context.Context, q web.Query) (web.Response, error) {
		if q.Query != "页面话题" || q.Limit != 1 {
			t.Fatal(q)
		}
		return web.Response{RetrievedAt: observed, Results: []web.Result{{URL: "http://127.0.0.1/"}, {Title: "公开网页", URL: "https://example.org/", Snippet: "简介"}}}, nil
	}), Read: func(context.Context, string) (publicweb.Page, error) {
		read++
		return publicweb.Page{Status: "success", Title: "标题", FinalURL: "https://example.org/next", RetrievedAt: observed, Paragraphs: []publicweb.Paragraph{{Text: "正文"}}}, nil
	}}
	for _, tc := range []struct{ kind, value, opts, want string }{
		{"search", "页面话题", `{"limit":1}`, "简介"},
		{"fetch", "https://example.org/", "{}", "正文"},
		{"fetch", "http://127.0.0.1/", "{}", "rejected"},
	} {
		out, err := host.Invoke(t.Context(), "", "", d.Request{Kind: tc.kind, Value: tc.value, Options: json.RawMessage(tc.opts)})
		if err != nil || !strings.Contains(string(out), tc.want) || strings.Contains(string(out), "127.0.0.1") {
			t.Errorf("%s: %s %v", tc.kind, out, err)
		}
	}
	if read != 1 {
		t.Fatal("private destination reached reader")
	}
}

func TestAsyncBoundariesAndParallelism(t *testing.T) {
	const valid = `return {queries:{q:ctx=>Object.keys(ctx)}, actions:{act:async ({tool,state})=>{
 const [a,b]=await Promise.all([tool.search('A'),tool.search('B')]);
 return {state,data:[a.status,b.status]}}}}`
	def, err := Inspect(t.Context(), valid)
	if err != nil {
		t.Fatal(err)
	}
	def.Capabilities = []d.Capability{{Action: "act", Uses: []string{"search"}}}
	state := json.RawMessage(`{"keep":1}`)
	call := d.Call{ID: "first", Name: "act"}
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		out, err := Evaluate(ctx, valid, def, call, state, true, time.Now(), d.Execution{Invoke: func(ctx context.Context, i int, r d.Request) (json.RawMessage, error) {
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if i == 0 {
				return json.RawMessage(`{"status":"failed","code":"timeout","reason":"请求超时"}`), nil
			}
			return Sample(ctx, i, r)
		}})
		if err == nil && (!bytes.Equal(out.State, state) || string(out.Data) != `["failed","ready"]`) {
			err = errors.New("failure damaged old data or changed call order")
		}
		done <- err
	}()
	for range 2 {
		select {
		case <-entered:
		case err := <-done:
			t.Fatal("not parallel", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	q, err := Run(ctx, valid, def, d.Call{Name: "q"}, state, false, time.Now())
	if err != nil || string(q.Data) != `["state","now"]` {
		t.Fatal("query blocked or leaked tools", err, string(q.Data))
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		expr string
		want error
	}{
		{`await tool.fetch("https://example.org")`, d.ErrCapabilityForbidden},
		{`await Promise.all(Array.from({length:7},()=>tool.search("q")))`, d.ErrOperationFailed},
		{`await tool.search("q",{limit:0})`, d.ErrOperationFailed},
		{`await inference.complete("用途",{prompt:"测试"})`, d.ErrOperationFailed},
		{`await inference.complete("用途",{prompt:"测试",schema:{$ref:"https://example.org/schema"}})`, d.ErrOperationFailed},
		{`await inference.complete("用途",{prompt:"测试",schema:{$ref:"#"}})`, d.ErrOperationFailed},
		{`await tool.generateImage("test",{referenceImages:["avatar:current"]})`, d.ErrOperationFailed},
		{`await agent.spawnTask("test",{expectsAction:"save"})`, d.ErrTaskForbidden},
	} {
		def.Capabilities[0].Uses = []string{"search", "image", "inference"}
		program := `return {actions:{act:async ({tool,agent,inference,state})=>{` + tc.expr + `;return {state}}}}`
		out, err := Evaluate(t.Context(), program, def, call, state, true, time.Now(), d.Execution{Invoke: func(context.Context, int, d.Request) (json.RawMessage, error) {
			t.Error("unexpected dispatch")
			return nil, d.ErrOperationFailed
		}})
		if !errors.Is(err, tc.want) || out.State != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
	}
	if _, err := Run(t.Context(), `return {queries:{q:async()=>1}}`, def, d.Call{Name: "q"}, state, false, time.Now()); !errors.Is(err, d.ErrOperationFailed) {
		t.Fatal("async query accepted", err)
	}
}

func TestAsyncReplayRejectsChangedCall(t *testing.T) {
	const program = `return {queries:{q:()=>1},actions:{act:async ({tool,state})=>{await tool.search("first",{limit:1});return {state}}}}`
	def, err := Inspect(t.Context(), program)
	if err != nil {
		t.Fatal(err)
	}
	def.Capabilities = []d.Capability{{Action: "act", Uses: []string{"search"}}}
	_, err = Evaluate(t.Context(), program, def, d.Call{Name: "act", ID: "repeat"}, json.RawMessage("{}"), true, time.Now(), d.Execution{Invoke: func(ctx context.Context, i int, r d.Request) (json.RawMessage, error) {
		// Simulate a mismatch in the recorded arguments for the second pass.
		copy(r.Options, []byte(`{"limit":2}`))
		return Sample(ctx, i, r)
	}})
	if !errors.Is(err, d.ErrStateChanged) {
		t.Fatal(err)
	}
}

func TestAsyncLimitsCheckedBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		kind, expr string
		count      int
	}{
		{"search", `tool.search("topic")`, 6},
		{"fetch", `tool.fetch("https://example.org/")`, 6},
		{"image", `tool.generateImage("海边")`, 2},
		{"inference", `inference.complete("提取",{prompt:"提取数字",schema:{type:"number"}})`, 6},
		{"task", `agent.spawnTask("任务",{expectsAction:"save"})`, 1},
	} {
		src := fmt.Sprintf(`return {queries:{q:()=>null},actions:{save:({state})=>({state}),act:async ({state,tool,inference,agent},args)=>{
  await Promise.all(Array.from({length:args.count},()=>%s));return {state}}}}`, tc.expr)
		def, err := Inspect(t.Context(), src)
		if err != nil {
			t.Fatal(err)
		}
		grant := d.Capability{Action: "act", Uses: []string{tc.kind}}
		if tc.kind == "task" {
			grant.ExpectsAction = "save"
		}
		def.Capabilities = []d.Capability{grant}
		call := d.Call{ID: "test", Name: "act", Args: json.RawMessage(fmt.Sprintf(`{"count":%d}`, tc.count))}
		if _, err := Run(t.Context(), src, def, call, json.RawMessage("{}"), true, time.Now()); err != nil {
			t.Fatal(tc.kind, err)
		}
		call.Args = json.RawMessage(fmt.Sprintf(`{"count":%d}`, tc.count+1))
		_, err = Evaluate(t.Context(), src, def, call, json.RawMessage("{}"), true, time.Now(), d.Execution{Invoke: func(context.Context, int, d.Request) (json.RawMessage, error) {
			t.Error("over budget request dispatched")
			return nil, d.ErrOperationFailed
		}})
		if !errors.Is(err, d.ErrOperationFailed) {
			t.Fatal(tc.kind, err)
		}
	}
}
