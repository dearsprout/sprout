package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/assistant"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	prompts "github.com/dearsprout/sprout/internal/features/prompts"
	blocks "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

// Exercise the actual runner, admission snapshot, discovery, nested volatile
// observations and final message projection through a loopback model.
func TestAvatarPrivateInferenceDoesNotEnterChat(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	snap, err := json.Marshal(prompts.Defaults().Bind(json.RawMessage(`{"fixture":true}`)))
	sqltest.Require(t, err)
	s.SetAdmissionSnapshot(func() json.RawMessage { return snap })
	var chats, compiles, checks atomic.Int32
	var selected atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var input struct {
			Model    string
			Tools    []struct{ Function llm.Tool }
			Messages []struct{ Content any }
		}
		if err := sqltest.DecodeModelFixture(bytes.NewReader(body), &input); err != nil {
			t.Error(err)
			return
		}
		raw := string(body)
		switch {
		case strings.Contains(raw, "头像提示词编译"):
			if input.Model != "main" || len(input.Tools) > 0 || strings.Contains(raw, "CHAT_PRIVATE_HISTORY") {
				t.Error("compiler received chat or tools")
			}
			compiles.Add(1)
			sqltest.WriteDynamicTaskModelResult(w, plan(4))
		case strings.Contains(raw, "头像生成结果质检"):
			if input.Model != "vision" || len(input.Tools) > 0 || !strings.Contains(raw, "data:image/png") || strings.Contains(raw, "CHAT_PRIVATE_HISTORY") {
				t.Error("inspection lost image or received extra context")
			}
			checks.Add(1)
			sqltest.WriteDynamicTaskModelResult(w, passed)
		default:
			if strings.Contains(raw, "PRIVATE_DESIGN") || strings.Contains(raw, strings.TrimSpace(blocks.Block("avatar/guardrails-main"))) {
				t.Error("private prompt leaked into chat")
			}
			switch chats.Add(1) {
			case 1, 4:
				if !strings.Contains(raw, "换头像、换形象、生成头像、恢复默认头像") {
					t.Error("missing avatar discovery description")
				}
				if chats.Load() == 4 {
					id := selected.Load().(string)
					if !strings.Contains(raw, "候选第 2 张") || !strings.Contains(raw, "方案2") || !strings.Contains(raw, `candidate_id=\"`+id+`\"`) || strings.Contains(raw, "data:image/") || strings.Contains(raw, "读取原图可用 artifact:") {
						t.Error("wrong candidate or repeated image")
					}
				}
				var names []string
				for _, d := range input.Tools {
					names = append(names, d.Function.Name)
				}
				sqltest.WriteNamespaceLoad(t, w, names, "load", "avatar")
			case 2:
				for _, d := range input.Tools {
					if d.Function.Name == "avatar.create" && (!strings.Contains(string(d.Function.Parameters), `"default":4`) || !strings.Contains(d.Function.Description, "选项卡")) {
						t.Error("incorrect creation schema")
					}
				}
				sqltest.WriteToolCall(w, "create", "avatar.create", `{"user_request":"换一只猫"}`)
			case 3:
				if !strings.Contains(raw, "awaiting_user") || !strings.Contains(raw, "方案4") {
					t.Error("missing public receipt")
				}
				sqltest.WriteDynamicTaskModelResult(w, "四张候选，你喜欢哪一张？")
			case 5:
				sqltest.WriteToolCall(w, "choose", "avatar.set", fmt.Sprintf(`{"candidate_id":%q}`, selected.Load()))
			case 6:
				sqltest.WriteDynamicTaskModelResult(w, "我换好啦")
			case 7:
				if strings.Contains(raw, "avatar_share") || strings.Contains(raw, "喜欢我现在的样子吗") || !strings.Contains(raw, "候选第 2 张") {
					t.Error("wrong selection history")
				}
				sqltest.WriteDynamicTaskModelResult(w, "收到")
			default:
				t.Error("unexpected chat call")
				sqltest.WriteDynamicTaskModelResult(w, "结束")
			}
		}
	}))
	defer upstream.Close()
	config := inference.Config{Endpoint: upstream.URL, Model: "main", Models: []string{"vision"}, ImageInputModels: []string{"vision"}}
	observe := assistant.ImageObservation(roles.Entry(runtimetest.New(inference.New(config), nil)), config.AcceptsImages, "avatar")
	gen := imageFunc(func(ctx context.Context, in media.ImageRequest) ([]byte, error) { return avatarRaster(t, 1), nil })
	rt := sqltest.NewRuntime(s, config, nil, nil, nil, nil, tools.WithModelImageInput(func(string) bool { return true }), tools.WithAvatarAssets(identity.NewAssets(t.TempDir())), tools.WithAvatarModel(observe), tools.WithImageGenerator(gen))
	defs := assistant.Registry{"chat": {Agent: agent.Agent{ID: "chat", Model: agent.Model{Ref: "main"}, Tools: []string{"*"}, Budget: agent.Budget{MaxSteps: 8}}, Skills: []string{"*"}}, "browser": {Agent: agent.Agent{ID: "browser", Model: agent.Model{Ref: "vision", ImageInput: true}}}}
	rt.SetAgents(func() assistant.Registry { return defs })
	rt.SetDefinitionResolver(func(ctx context.Context, _ prompts.Snapshot) (context.Context, assistant.Registry, error) {
		return ctx, defs, nil
	})
	worker, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- rt.Run(worker) }()
	defer func() { stop(); sqltest.Require(t, <-done) }()
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "CHAT_PRIVATE_HISTORY 换一只猫"})
	sqltest.Require(t, err)
	wait := func(id string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			w, err := s.WorkByID(ctx, session.ID, id)
			sqltest.Require(t, err)
			if w.State == "completed" {
				break
			}
			if w.State == "failed" || time.Now().After(deadline) {
				t.Fatalf("state %s error %s chat %d compile %d check %d", w.State, w.Error, chats.Load(), compiles.Load(), checks.Load())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait(work.ID)
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages[len(messages)-1].Attachments) != 4 || compiles.Load() != 1 || checks.Load() != 4 || chats.Load() != 3 {
		t.Fatal("unexpected calls or attachments", chats.Load(), compiles.Load(), checks.Load())
	}

	api := server.New(s, server.Config{Models: []string{"main"}})
	path := "/api/v1/sessions/" + session.ID + "/messages"
	verify := func(m chatdata.Message, offset int) {
		t.Helper()
		var list, anchor []chatdata.Message
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", path, "", 200), &list))
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", path+"?around="+m.ID+"&limit=1", "", 200), &anchor))
		wire, err := json.Marshal(m)
		sqltest.Require(t, err)
		var expected chatdata.Message
		sqltest.Require(t, json.Unmarshal(wire, &expected))
		if len(anchor) != 1 || !reflect.DeepEqual(anchor[0], expected) || !reflect.DeepEqual(list[len(list)-offset], expected) {
			t.Fatalf("API mismatch for %s", m.ID)
		}
		sqltest.ReadMessageReplySSE(t, ctx, api, session.ID, expected)
	}
	source := messages[len(messages)-1]
	for i, a := range source.Attachments {
		if a.Choice == nil || a.Choice.Number != i+1 || a.Choice.Title != fmt.Sprintf("方案%d", i+1) {
			t.Fatalf("missing choice: %+v", a)
		}
	}
	verify(source, 1)
	photo := source.Attachments[1]
	var id string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT candidate_id FROM avatar_candidates WHERE artifact_id=?", photo.ID).Scan(&id))
	selected.Store(id)
	send := func(body string) {
		var accepted workdata.Work
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "POST", path, body, 202), &accepted))
		wait(accepted.ID)
	}
	send(fmt.Sprintf(`{"text":"选第 2 张","replyTo":{"messageId":%q,"artifactId":%q}}`, source.ID, photo.ID))
	messages, err = s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	reply := messages[len(messages)-2]
	if len(reply.Cards) != 1 {
		t.Fatalf("share missing: %+v", reply)
	}
	ref := reply.Cards[0]
	if ref.Kind != "avatar_share" || ref.ID != id || ref.SessionID != session.ID || ref.ArtifactID != photo.ID || ref.Title != "我换了新形象" || ref.Summary != "喜欢我现在的样子吗？分享给朋友看看" {
		t.Fatalf("share mismatch: %+v", ref)
	}
	verify(reply, 2)
	send(`{"text":"好了"}`)
	if chats.Load() != 7 {
		t.Fatal(chats.Load())
	}
}
