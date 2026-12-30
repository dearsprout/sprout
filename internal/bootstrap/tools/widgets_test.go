package tools_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestWidgetsInChat(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	_, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Text: "展示"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "widgets", time.Minute)
	sqltest.Require(t, err)
	root := t.TempDir()
	files, err := fileexec.Open(root, t.TempDir(), nil)
	sqltest.Require(t, err)
	defer files.Close()
	r := tools.New(s, nil, nil, nil, nil, nil, tools.WithWorkspaceFiles(files))
	visible := func(spec llm.Tool) bool { return strings.HasPrefix(spec.Name, "widget.") }
	resident := map[string]string{}
	for _, spec := range r.DeferredSpecs(ctx, w, nil) {
		if visible(spec) {
			resident[spec.Name] = spec.Description
		}
	}
	if len(resident) != 3 || resident[data.CreateHTML] == "" || resident[data.ReadHTML] == "" || resident[data.ReviseHTML] == "" {
		t.Fatal("resident tools", resident)
	}
	for _, rule := range []string{"1 MiB", "64 KiB", "fallback_text", "--sprout-widget-surface", "--sprout-widget-text", "--sprout-widget-accent", "--sprout-widget-on-accent", "min-width:0", "getState(", "setState(", "sprout-widget-state", "禁止联网请求", "embed_token"} {
		if !strings.Contains(resident[data.CreateHTML], rule) {
			t.Errorf("resident widget description missing %q", rule)
		}
	}
	for _, background := range []workdata.Submission{{Kind: "chat", Scheduled: true}, {Kind: "chat", DeviceBinding: workdata.DeviceBinding{VoiceCallID: "voice"}, DelegationContinuation: true}, {Kind: "subagent"}, {Kind: "chat", BackgroundSilent: true}} {
		if slices.ContainsFunc(r.Specs(ctx, workdata.Work{Submission: background}), visible) {
			t.Fatal("background tools", background.Kind)
		}
	}
	call := func(name string, args map[string]any, valid bool) string {
		t.Helper()
		b, err := json.Marshal(args)
		sqltest.Require(t, err)
		c := tool.Call{ToolCall: llm.ToolCall{ID: record.NewID(), Name: name, Arguments: string(b)}, Step: 2}
		raw := sqltest.Invoke(r, ctx, w, c)
		var out struct {
			ID    string `json:"widget_id"`
			Token string `json:"embed_token"`
			Error string `json:"error"`
		}
		sqltest.Require(t, json.Unmarshal([]byte(raw), &out))
		if !valid {
			if out.Error == "" {
				t.Fatalf("accepted invalid %s", name)
			}
			return ""
		}
		if out.Error != "" || !data.ValidID(out.ID) || out.Token != data.Token(out.ID) {
			t.Fatal(name, raw)
		}
		recovered, found, err := r.RecoverInterruptedEffect(ctx, w, c)
		if err != nil || !found || raw != recovered {
			t.Fatal("lost receipt", err, found, raw, recovered)
		}
		return out.ID
	}
	large := strings.Repeat("a", data.MaxHTML-1) + "<"
	unused := call(data.CreateHTML, map[string]any{"html": large}, true)
	call(data.CreateHTML, map[string]any{"html": large + "x"}, false)
	call(data.CreateHTML, map[string]any{"html": "ok", "fallback_text": strings.Repeat("中", 121)}, false)
	file := func(name, html string) {
		p := filepath.Join(root, name)
		sqltest.Require(t, os.MkdirAll(filepath.Dir(p), 0700))
		sqltest.Require(t, os.WriteFile(p, []byte(html), 0600))
	}
	file("workspace/charts/a.HTM", large)
	file("workspace/too.html", large+"x")
	file("workspace/not.txt", "x")
	file("workspace/your_files/a.html", "x")
	file("workspace/visual_grounding/a.html", "x")
	file("private.html", "other")
	sqltest.Require(t, os.Symlink("../private.html", filepath.Join(root, "workspace/link.html")))
	for _, path := range []string{"workspace/too.html", "../private.html", "file:///private.html", "file://other/workspace/charts/a.HTM", "sandbox://workspace/%2e%2e/private.html", "/tmp/a.html", "workspace/not.txt", "~/private.html", "workspace/your_files/a.html", "workspace/visual_grounding/a.html", "workspace/link.html", "https://example.org/a.html"} {
		call(data.CreateHTMLFile, map[string]any{"path": path}, false)
	}
	for _, prefix := range []string{"", "/workspace/", "~/workspace/", "file:///workspace/", "sandbox://workspace/"} {
		call(data.CreateHTMLFile, map[string]any{"path": prefix + "charts/a.HTM"}, false)
	}
	for _, prefix := range []string{"workspace/", root + "/workspace/"} {
		call(data.CreateHTMLFile, map[string]any{"path": prefix + "charts/a.HTM"}, true)
	}
	file("workspace/charts/a.HTM", "<button>点击</button>")
	id := call(data.CreateHTMLFile, map[string]any{"path": "workspace/charts/a.HTM", "fallback_text": "按钮"}, true)
	call(data.Present, map[string]any{"widget_id": record.NewID()}, false)
	call(data.Present, map[string]any{"widget_id": id}, true)
	call(data.Present, map[string]any{"widget_id": id}, true)
	now := call(data.CreateHTML, map[string]any{"html": "<p>立即</p>", "present_now": true}, true)
	middle := call(data.CreateHTML, map[string]any{"html": "<p>中间</p>"}, true)
	sqltest.Require(t, s.PublishIntermediateMessage(ctx, w, 3, "还有"+data.Token(middle)))
	final := call(data.CreateHTML, map[string]any{"html": "<p>HTML不可进入事件</p>", "display_text": "图表", "fallback_text": "剩余 2 GB"}, true)
	sqltest.Require(t, s.FinishWithQuickReplies(ctx, w, "前"+data.Token(id)+data.Token(final)+"后", []chatdata.QuickReplyOption{{ID: "one", Text: "继续"}, {ID: "two", Text: "停止"}}))
	msgs, err := s.Messages(ctx, sid, 20)
	sqltest.Require(t, err)
	if len(msgs) != 5 || msgs[4].QuickReplies == nil || msgs[4].Text != "前"+data.Token(final)+"后" {
		t.Fatal(msgs)
	}
	for i, want := range []string{id, now, middle, final} {
		refs := msgs[i+1].Cards
		if len(refs) != 1 || refs[0].ID != want || refs[0].Kind != "widget" || refs[0].SessionID != sid || refs[0].ID == unused {
			t.Fatal(refs)
		}
	}
	events, err := s.Events(ctx, sid, 0, 50)
	sqltest.Require(t, err)
	n := 0
	for _, e := range events {
		if e.Type != "message.created" || sqltest.EventMessage(t, e).Role != "assistant" {
			continue
		}
		n++
		var body chatdata.Message
		sqltest.Require(t, json.Unmarshal(e.Data, &body))
		if sqltest.EventMessage(t, e).Text != msgs[n].Text || len(body.Cards) != 1 || body.Cards[0].ID != msgs[n].Cards[0].ID || strings.Contains(string(e.Data), "HTML不可进入事件") {
			t.Fatal("event mismatch", n, string(e.Data))
		}
	}
	if n != 4 {
		t.Fatal(n)
	}
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: sid})
	sqltest.Require(t, err)
	inherited, err := s.Messages(ctx, fork.ID, 20)
	sqltest.Require(t, err)
	if len(inherited) != 5 || inherited[4].Text != "前剩余 2 GB后" || len(inherited[4].Cards) != 0 {
		t.Fatal(inherited)
	}
}

func TestWidgetReadAndRevision(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	r := tools.New(s, nil, nil, nil, nil, nil)
	claim := func(sid string) workdata.Work {
		t.Helper()
		_, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Text: "卡片"})
		sqltest.Require(t, err)
		w, err := s.Claim(ctx, "edit", time.Minute)
		sqltest.Require(t, err)
		return w
	}
	w := claim(sid)
	type result struct {
		ID          string          `json:"widget_id"`
		Token       string          `json:"embed_token"`
		Presented   bool            `json:"presented"`
		Title       string          `json:"display_text"`
		Summary     string          `json:"fallback_text"`
		State       json.RawMessage `json:"state"`
		Version     int64           `json:"state_version"`
		Next        int             `json:"next_offset"`
		HTML, Error string
	}
	call := func(name, args string, ok bool) result {
		t.Helper()
		c := tool.Call{ToolCall: llm.ToolCall{ID: record.NewID(), Name: name, Arguments: args}, Step: 1}
		raw := sqltest.Invoke(r, ctx, w, c)
		var out result
		sqltest.Require(t, json.Unmarshal([]byte(raw), &out))
		if ok != (out.Error == "") {
			t.Fatalf("%s: %.200s", name, raw)
		}
		if name == data.ReviseHTML {
			recovered, found, err := r.RecoverInterruptedEffect(ctx, w, c)
			sqltest.Require(t, err)
			if found != ok || ok && recovered != raw {
				t.Fatal("revision recovery", found, recovered)
			}
		}
		return out
	}
	src := call(data.CreateHTML, `{"html":"<p>aaa</p>\n<p>雪</p>","display_text":"树","fallback_text":"树上有雪","present_now":true}`, true)
	args := `{"widget_id":"` + src.ID + `"`
	first := call(data.ReadHTML, args+`,"limit":1}`, true)
	if first.ID != src.ID || first.Title != "树" || first.Summary != "树上有雪" || first.HTML != "<p>aaa</p>\n" || first.Next != 2 || first.Version != 0 || string(first.State) != "{}" {
		t.Fatal(first)
	}
	st, err := s.UpdateWidgetState(ctx, sid, src.ID, data.State{Value: json.RawMessage(`{"angle":33}`)})
	sqltest.Require(t, err)
	last := call(data.ReadHTML, args+`,"offset":2}`, true)
	if last.HTML != "<p>雪</p>" || last.Next != 0 || last.Version != st.Version || string(last.State) != string(st.Value) {
		t.Fatal(last)
	}
	for _, bad := range []string{`{}`, `{"widget_id":"bad"}`, args + `,"offset":0}`, args + `,"offset":3}`, args + `,"limit":0}`, args + `,"limit":401}`, args + `,"session_id":"other"}`} {
		call(data.ReadHTML, bad, false)
	}
	for _, edits := range []string{
		`[]`, `null`, `[null]`, `[{}]`, `[{"old_text":"雪"}]`, `[{"new_text":"雨"}]`, `[{"old_text":"雪","new_text":null}]`,
		`[{"old_text":"","new_text":"雨"}]`, `[{"old_text":"雪","new_text":"雨","extra":true}]`,
		`[{"old_text":"aa","new_text":"雨"}]`, `[{"old_text":"<p>","new_text":"<br>"}]`,
		`[{"old_text":"雪","new_text":"雨"},{"old_text":"雪","new_text":"雾"}]`,
		`[{"old_text":"雪","new_text":"<script src='external.js'></script>"}]`,
	} {
		call(data.ReviseHTML, args+`,"present_now":true,"edits":`+edits+`}`, false)
	}
	change := args + `,"edits":[{"old_text":"雪","new_text":"雨"},{"old_text":"雨","new_text":"雾"},{"old_text":"aaa","new_text":""}]`
	call(data.ReviseHTML, change+`,"display_text":"a\nb"}`, false)
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM widgets").Scan(&n))
	if n != 1 {
		t.Fatal("partial edit was saved", n)
	}
	newCard := call(data.ReviseHTML, change+`,"present_now":true,"display_text":"新树"}`, true)
	if !newCard.Presented || newCard.ID == src.ID || newCard.Token != data.Token(newCard.ID) {
		t.Fatal(newCard)
	}
	got, err := s.Widget(ctx, sid, newCard.ID)
	sqltest.Require(t, err)
	if got.HTML != "<p></p>\n<p>雾</p>" || got.DisplayText != "新树" || got.FallbackText != "树上有雪" || got.Version != st.Version || string(got.Value) != string(st.Value) {
		t.Fatal(got)
	}
	_, err = s.UpdateWidgetState(ctx, sid, newCard.ID, data.State{Version: got.Version, Value: json.RawMessage(`{"angle":90}`)})
	sqltest.Require(t, err)
	original, err := s.Widget(ctx, sid, src.ID)
	sqltest.Require(t, err)
	if original.HTML != "<p>aaa</p>\n<p>雪</p>" || original.DisplayText != "树" || original.Version != st.Version || string(original.Value) != string(st.Value) {
		t.Fatal("edited original", original)
	}
	sqltest.Require(t, s.Finish(ctx, w, newCard.Token, ""))
	msgs, err := s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	if len(msgs) != 3 || msgs[1].Text != src.Token || msgs[2].Text != newCard.Token {
		t.Fatal("unexpected presentation", msgs)
	}
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	w = claim(other.ID)
	call(data.ReadHTML, args+`}`, false)
	call(data.ReviseHTML, change+`}`, false)
}
