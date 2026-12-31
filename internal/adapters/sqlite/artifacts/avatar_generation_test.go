package artifacts_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	tools "github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func avatarRaster(t *testing.T, shade uint8) []byte {
	t.Helper()
	var b bytes.Buffer
	im := image.NewGray(image.Rect(0, 0, 16, 16))
	im.SetGray(0, 0, color.Gray{Y: shade})
	sqltest.Require(t, png.Encode(&b, im))
	return b.Bytes()
}

func TestAvatarParallelMediaAndAutomaticReply(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	home := t.TempDir()
	assets := identity.NewAssets(home)
	base, kind, err := assets.OpenImage(identity.ResolveAvatar(identitydata.AvatarState{}).ImagePath)
	sqltest.Require(t, err)
	original, err := io.ReadAll(base)
	sqltest.Require(t, err)
	base.Close()
	want := "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(original)
	response := "data:image/png;base64," + base64.StdEncoding.EncodeToString(avatarRaster(t, 1))
	var calls atomic.Int32
	ready := make(chan struct{})
	images := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input struct {
				Messages []struct{ Content []map[string]string }
			}
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Input.Messages) != 1 || len(in.Input.Messages[0].Content) != 2 || in.Input.Messages[0].Content[0]["image"] != want {
			t.Error("missing or incorrect default portrait")
		}
		if calls.Add(1) == 4 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(4 * time.Second):
			t.Error("four calls failed to overlap")
		}
		fmt.Fprintf(w, `{"output":{"choices":[{"message":{"content":[{"image":%q}]}}]}}`, response)
	}))
	defer images.Close()
	var round atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role, Content string
				ID            string `json:"tool_call_id"`
			}
			Tools []struct{ Function llm.Tool }
		}
		if sqltest.DecodeModelFixture(r.Body, &input) != nil || len(input.Messages) == 0 {
			t.Error("bad request")
			return
		}
		var names []string
		for _, def := range input.Tools {
			names = append(names, def.Function.Name)
		}
		switch round.Add(1) {
		case 1:
			if slices.Contains(names, "avatar.get") || slices.Contains(names, "media.generate_image") {
				t.Error("image tools resident")
			}
			sqltest.WriteNamespaceLoad(t, w, names, "load", "avatar", "media")
		case 2:
			for _, name := range []string{"avatar.create", "avatar.edit", "avatar.get", "avatar.set", "avatar.clear", "media.generate_image"} {
				if !slices.Contains(names, name) {
					t.Errorf("missing %s", name)
				}
			}
			var batch []any
			for i := 1; i <= 4; i++ {
				args := fmt.Sprintf(`{"path":"a%d.png","prompt":"candidate %d","reference_images":["avatar:current"]}`, i, i)
				batch = append(batch, map[string]any{"id": fmt.Sprint(i), "type": "function", "function": map[string]string{"name": "media.generate_image", "arguments": args}})
			}
			raw, _ := json.Marshal(batch)
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"我来画。","tool_calls":%s}}]}`, raw)
		case 3:
			var ids []string
			for _, m := range input.Messages {
				if m.Role == "tool" && m.ID != "load" {
					ids = append(ids, m.ID)
					if strings.Contains(m.Content, `"error"`) {
						t.Errorf("image failed %s", m.Content)
					}
				}
			}
			if !slices.Equal(ids, []string{"1", "2", "3", "4"}) {
				t.Errorf("unordered receipts %v", ids)
			}
			sqltest.WriteDynamicTaskModelResult(w, "四张都已生成")
		}
	}))
	defer upstream.Close()
	generator := inference.NewImages(inference.ImageConfig{Protocol: "bailian-token-plan-image", Endpoint: images.URL, Model: "qwen-image-3.0-pro", APIKey: "fixture"})
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: upstream.URL, Model: "fixture"}, nil, nil, nil, nil, tools.WithAvatarAssets(assets), tools.WithWorkspaceFiles(sqltest.Workspace(t)), tools.WithImageGenerator(generator))
	worker, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runtime.Run(worker) }()
	defer func() { cancel(); sqltest.Require(t, <-done) }()
	work, err := s.Submit(ctx, workdata.Submission{Kind: "chat", SessionID: session.ID, Text: "画四张"})
	sqltest.Require(t, err)
	deadline := time.Now().Add(12 * time.Second)
	for {
		state, err := s.WorkByID(ctx, session.ID, work.ID)
		sqltest.Require(t, err)
		if state.State == "completed" {
			break
		}
		if state.State == "failed" || time.Now().After(deadline) {
			t.Fatalf("state %s %s, round %d", state.State, state.Error, round.Load())
		}
		time.Sleep(25 * time.Millisecond)
	}
	items, err := s.Artifacts(ctx, session.ID)
	sqltest.Require(t, err)
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if calls.Load() != 4 || len(items) != 4 || len(messages) != 7 || messages[1].Text != "我来画。" || messages[6].Text != "四张都已生成" || len(messages[6].Attachments) != 0 {
		t.Fatalf("calls %d saved %d messages %+v", calls.Load(), len(items), messages)
	}
	seen := map[string]bool{}
	for _, m := range messages[2:6] {
		if m.Role != "assistant" || m.Text != "" || len(m.Attachments) != 1 || m.Attachments[0].Choice != nil || seen[m.Attachments[0].ID] {
			t.Fatal(m)
		}
		seen[m.Attachments[0].ID] = true
	}
}

type captureImages struct {
	requests []media.ImageRequest
	data     []byte
	protocol string
}

func (c *captureImages) ImageProtocol(context.Context) string { return c.protocol }
func (c *captureImages) GenerateImage(_ context.Context, in media.ImageRequest) ([]byte, error) {
	c.requests = append(c.requests, in)
	return c.data, nil
}

func TestAvatarSessionToolsAndEvent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "private"})
	sqltest.Require(t, err)
	home := t.TempDir()
	assets := identity.NewAssets(home)
	docs := identity.NewDocuments(home)
	fs, err := fileexec.Open(t.TempDir(), t.TempDir(), nil)
	sqltest.Require(t, err)
	defer fs.Close()
	add := func(session string, n uint8) artifacts.Artifact {
		result, _, err := s.ImportImage(ctx, session, artifacts.ImageImport{RequestID: fmt.Sprint(n), Name: "avatar.png", Content: avatarRaster(t, n)})
		sqltest.Require(t, err)
		return result.Artifact
	}
	first, second, foreign, deleted := add(session.ID, 1), add(session.ID, 2), add(other.ID, 3), add(session.ID, 4)
	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, deleted.ID))
	_, err = s.Submit(ctx, workdata.Submission{Kind: "chat", SessionID: session.ID, Text: "设置形象"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "avatars", time.Minute)
	sqltest.Require(t, err)
	gen := &captureImages{data: avatarRaster(t, 5), protocol: "bailian-token-plan-image"}
	reg := tools.New(s, nil, nil, docs, nil, nil, tools.WithAvatarAssets(assets), tools.WithWorkspaceFiles(fs), tools.WithImageGenerator(gen), tools.WithModelImageInput(func(string) bool { return true }), tools.WithAvatarModel(avatarObserver))
	invoke := func(id, name, args string) string {
		t.Helper()
		v := sqltest.Invoke(reg, ctx, work, tool.Call{ToolCall: llm.ToolCall{ID: id, Name: name, Arguments: args}})
		if strings.Contains(v, "assets/avatar") || strings.Contains(v, home) {
			t.Fatal("path leak")
		}
		return v
	}
	status := func(name, args string) map[string]any {
		t.Helper()
		got := invoke(name, name, args)
		var out map[string]any
		sqltest.Require(t, json.Unmarshal([]byte(got), &out))
		if out["error"] != nil {
			t.Fatal(got)
		}
		return out
	}
	const portrait = "workspace/avatars/builtin/sprout.jpg"
	const userFile = "workspace/avatars/sprout.jpg"
	sqltest.Require(t, fs.CreateFile(portrait, []byte("previous release")))
	sqltest.Require(t, fs.CreateFile(userFile, []byte("custom")))
	initial := status("avatar.get", "{}")
	if !strings.Contains(fmt.Sprint(initial["description"]), "嫩绿") || initial["is_default"] != true || initial["has_image"] != true || initial["has_working_darkmode_image"] != true {
		t.Fatal(initial)
	}
	images, _ := initial["image_paths"].(map[string]any)
	videos, _ := initial["video_paths"].(map[string]any)
	if images["main"] != portrait || images["main_dark"] != "workspace/avatars/builtin/sprout_dark.jpg" || len(videos) != 2*len(identitydata.VideoNames()) || initial["unavailable_paths"] != nil {
		t.Fatal(initial)
	}
	for _, paths := range []map[string]any{images, videos} {
		for _, p := range paths {
			f, _, err := fs.OpenFile(p.(string))
			sqltest.Require(t, err)
			f.Close()
		}
	}
	readCopy := func(path string) []byte {
		t.Helper()
		f, _, err := fs.OpenFile(path)
		sqltest.Require(t, err)
		defer f.Close()
		data, err := io.ReadAll(f)
		sqltest.Require(t, err)
		return data
	}
	for _, item := range identity.Defaults().Assets {
		if fmt.Sprintf("%x", sha256.Sum256(readCopy("workspace/avatars/builtin/"+item.File))) != item.SHA256 {
			t.Fatal(item.File)
		}
	}
	call := tool.Call{ToolCall: llm.ToolCall{ID: "portrait", Name: "file.read", Arguments: fmt.Sprintf(`{"path":%q}`, images["main"])}}
	if got := sqltest.InvokeAuthorized(reg, ctx, work, call, permissions.Action{}); got.Outcome != toolresult.ToolCompleted || len(got.Images) != 1 {
		t.Fatal("cannot read built-in portrait", got.Content)
	}
	cursor := fs.Cursor()
	status("avatar.get", "{}")
	if cursor != fs.Cursor() || string(readCopy(userFile)) != "custom" {
		t.Fatal("unexpected avatar rewrite")
	}
	for _, name := range []string{"avatar.create", "avatar.edit", "avatar.get", "avatar.set", "avatar.clear", "media.generate_image"} {
		entry, _ := reg.LookupEntry(name)
		if !entry.ForegroundOnly() || entry.Approval != nil {
			t.Fatal("wrong permissions", name)
		}
		voice := work
		voice.VoiceCallID = "call"
		if !reg.Available(entry, voice) {
			t.Fatal("voice parity", name)
		}
		for _, patch := range []func(*workdata.Work){
			func(w *workdata.Work) { w.Scheduled = true }, func(w *workdata.Work) { w.BackgroundSilent = true }, func(w *workdata.Work) { w.Kind = "subagent" }, func(w *workdata.Work) { w.DelegationDepth = 1 }, func(w *workdata.Work) { w.DelegationContinuation = true },
		} {
			blocked := work
			patch(&blocked)
			if reg.Available(entry, blocked) || !strings.Contains(sqltest.Invoke(reg, ctx, blocked, tool.Call{ToolCall: llm.ToolCall{Name: name, Arguments: `{"reset":true}`}}), "unavailable") {
				t.Fatal("background access", name)
			}
		}
	}
	if _, ok := reg.LookupEntry("media.attach_images"); ok || !strings.Contains(invoke("attach", "media.generate_image", `{"path":"draft.png","prompt":"x","attach":false}`), `"error"`) {
		t.Fatal("retired tool contract")
	}
	if !strings.Contains(invoke("dark", "avatar.set", fmt.Sprintf(`{"candidate_id":"bad","darkmode_image":%q}`, first.ID)), "unexpected tool parameters") {
		t.Fatal("default variant patch allowed")
	}
	for _, bad := range []string{foreign.ID, foreign.Path, "artifact:" + foreign.ID, deleted.ID, deleted.Path, "../../tmp/test.png", "/etc/passwd", "~/workspace/../other.png", "https://example.org/b.png", ""} {
		if got := invoke("bad", "avatar.set", fmt.Sprintf(`{"candidate_id":%q}`, bad)); !strings.Contains(got, `"error"`) {
			t.Fatal(got)
		}
		if got := invoke("bad", "media.generate_image", fmt.Sprintf(`{"path":"test.png","prompt":"a","reference_images":[%q]}`, bad)); !strings.Contains(got, `"error"`) {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{`{}`, `{"reset":false}`, `{"reset":true,"image":"test.png"}`, `{"image":"avatar:current"}`} {
		if got := invoke("invalid", "avatar.set", bad); !strings.Contains(got, `"error"`) {
			t.Fatal(got)
		}
	}
	if status("avatar.get", "{}")["revision"] != initial["revision"] {
		t.Fatal("invalid update changed avatar")
	}
	for _, refs := range []string{`[]`, `["a","b","c","d"]`, `[null]`} {
		if got := invoke("bad", "media.generate_image", fmt.Sprintf(`{"path":"x.png","prompt":"a","reference_images":%s}`, refs)); !strings.Contains(got, `"error"`) {
			t.Fatal(got)
		}
	}
	gen.protocol = "image_generation"
	if got := invoke("old", "media.generate_image", `{"path":"out.png","prompt":"edit","reference_images":["avatar:current"]}`); !strings.Contains(got, "不支持参考图") {
		t.Fatal(got)
	}
	gen.protocol = "bailian-token-plan-image"
	if got := invoke("oversize", "media.generate_image", fmt.Sprintf(`{"path":"x.png","prompt":%q}`, strings.Repeat("图", 2667))); !strings.Contains(got, "8000") {
		t.Fatal(got)
	}
	if len(gen.requests) != 0 {
		t.Fatal("invalid generation reached provider")
	}
	theme := "#335577"
	state, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ChatThemeColorOverride: &theme})
	sqltest.Require(t, err)
	api := httptest.NewServer(server.New(s, server.Config{Identity: docs, AvatarAssets: assets}))
	defer api.Close()
	eventsCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(eventsCtx, "GET", api.URL+"/api/v1/assistant/identity/events", nil)
	sqltest.Require(t, err)
	stream, err := api.Client().Do(req)
	sqltest.Require(t, err)
	defer stream.Body.Close()
	scanner := bufio.NewScanner(stream.Body)
	next := func() int64 {
		t.Helper()
		for scanner.Scan() {
			if raw, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var v struct{ Avatar struct{ Revision int64 } }
				sqltest.Require(t, json.Unmarshal([]byte(raw), &v))
				return v.Avatar.Revision
			}
		}
		t.Fatal("missing identity event", scanner.Err())
		return -1
	}
	if next() != state.Revision {
		t.Fatal("wrong initial revision")
	}
	candidate := func(id string, n uint8) string {
		gen.data = avatarRaster(t, n)
		got := invoke(id, "avatar.create", `{"user_request":"设计一个头像","num_options":1}`)
		var v struct{ Candidates []identitydata.CandidateInfo }
		if json.Unmarshal([]byte(got), &v) != nil || len(v.Candidates) != 1 {
			t.Fatal(got)
		}
		return fmt.Sprintf(`{"candidate_id":%q}`, v.Candidates[0].ID)
	}
	firstArg, secondArg := candidate("first", 1), candidate("second", 2)
	gen.requests = nil
	all := status("avatar.set", firstArg)
	if all["revision"] != float64(state.Revision+1) || all["is_default"] != false || all["status"] != "pending" || all["has_working_image"] != false || next() != state.Revision+1 {
		t.Fatal(all)
	}
	prompt := strings.Repeat("x", 8000)
	args := fmt.Sprintf(`{"path":"out.png","prompt":%q,"reference_images":[%q,%q,"avatar:current"]}`, prompt, first.Path, second.ID)
	result := invoke("gen", "media.generate_image", args)
	if strings.Contains(result, `"error"`) || invoke("gen", "media.generate_image", args) != result || len(gen.requests) != 1 || len(gen.requests[0].References) != 3 || !bytes.Equal(gen.requests[0].References[2].Data, avatarRaster(t, 1)) {
		t.Fatal("reference order/idempotency", result)
	}
	if got := invoke("gen-new-id", "media.generate_image", args); !strings.Contains(got, "已有文件") || len(gen.requests) != 1 {
		t.Fatal("duplicate path reached provider", got)
	}
	replaced := status("avatar.set", secondArg)
	if replaced["has_darkmode_image"] != false || replaced["has_working_image"] != false || replaced["has_working_darkmode_image"] != false {
		t.Fatal(replaced)
	}
	if got := invoke("gen", "media.generate_image", args); !strings.Contains(got, `"error"`) || len(gen.requests) != 1 {
		t.Fatal("signature ignored changed current image")
	}
	after, err := s.Avatar(ctx)
	sqltest.Require(t, err)
	if after.ChatThemeColor == nil || *after.ChatThemeColor != identity.DefaultThemeColor {
		t.Fatal("missing theme for gray candidate")
	}
	reset := status("avatar.clear", "{}")
	cleared, err := s.Avatar(ctx)
	sqltest.Require(t, err)
	if reset["is_default"] != true || cleared.ImagePath != "" || cleared.ChatThemeColor != nil || cleared.WorkingImagePath != nil || cleared.WorkingDarkmodeImagePath != nil || cleared.DarkmodeImagePath != nil || cleared.ChatThemeColorOverride == nil || *cleared.ChatThemeColorOverride != theme {
		t.Fatal("incomplete reset")
	}
	if _, err = s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ExpectedRevision: &after.Revision, WorkingImagePath: &after.ImagePath}); err == nil {
		t.Fatal("a stale patch could overwrite a reset")
	}
	var draft artifacts.Artifact
	sqltest.Require(t, json.Unmarshal([]byte(result), &draft))
	history := []agent.Item{agent.Text("user", "照片").WithAttachmentRefs([]artifacts.Artifact{first})}
	for i := range 10 {
		call := tool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: "file.read", Arguments: fmt.Sprintf(`{"path":"artifact:%s"}`, draft.ID)}}
		got := sqltest.InvokeAuthorized(reg, ctx, work, call, permissions.Action{})
		if got.Outcome != toolresult.ToolCompleted || len(got.Images) != 1 {
			t.Fatal("cannot read draft", got.Content)
		}
		history = append(history, agent.ToolResult(call.ID, 1, got.Outcome, got.Content, got.Images...))
	}
	resolved, err := reg.ResolveModelImages(ctx, work, history)
	sqltest.Require(t, err)
	for i, m := range resolved {
		if i == 0 || i >= 4 {
			if len(m.Images) != 1 {
				t.Fatal("missing recent or user image", i)
			}
		} else if len(m.Images) != 0 || !strings.Contains(m.Text(), "artifact:"+draft.ID) || !strings.Contains(m.Text(), "省略") || len(history[i].Images) != 1 {
			t.Fatal("missing re-read hint", i, m.Text())
		}
	}
	sqltest.Require(t, s.Finish(ctx, work, "完成", ""))
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	card, final := messages[len(messages)-2], messages[len(messages)-1]
	if len(card.Attachments) != 1 || card.Attachments[0].Path != "workspace/your_files/out.png" || card.Text != "" ||
		len(final.Attachments) != 2 || final.Attachments[0].Choice == nil || final.Attachments[1].Choice == nil || final.Text != "完成" {
		t.Fatal(card, final)
	}
}
