package stickers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/features/assistant"
	prompts "github.com/dearsprout/sprout/internal/features/prompts"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestChatStickerToolsAndPrivateDescription(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	snapshot := prompts.Defaults().Bind(json.RawMessage(`{"fixture":true}`))
	snap, err := json.Marshal(snapshot)
	sqltest.Require(t, err)
	s.SetAdmissionSnapshot(func() json.RawMessage { return snap })
	photo, _, err := s.ImportImage(ctx, sid, artifacts.ImageImport{RequestID: record.NewID(), Name: "dog.png", Content: raster(t, 18)})
	sqltest.Require(t, err)
	var calls, images atomic.Int32
	var created atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var req struct {
			Model    string
			Tools    []struct{ Function llm.Tool }
			Messages []struct {
				Role    string
				Content any
			}
		}
		if err := sqltest.DecodeModelFixture(bytes.NewReader(body), &req); err != nil || len(req.Messages) == 0 {
			t.Error(err)
			return
		}
		raw := string(body)
		if req.Model == "vision" {
			if strings.Count(raw, "data:image/png") != 1 || len(req.Tools) > 0 || strings.Contains(raw, "PRIVATE_CHAT") || !strings.Contains(raw, "表情包起名") {
				t.Error("incorrect image-only observation")
			}
			images.Add(1)
			sqltest.WriteDynamicTaskModelResult(w, `{"title":"好耶","description":"小狗开心地挥爪，适合欢呼。" }`)
			return
		}
		if strings.Contains(raw, "data:image/") {
			t.Error("image leaked into chat")
		}
		var names []string
		for _, spec := range req.Tools {
			names = append(names, spec.Function.Name)
		}
		last, _ := req.Messages[len(req.Messages)-1].Content.(string)
		switch calls.Add(1) {
		case 1:
			if !strings.Contains(last, "sticker_id") || !strings.Contains(last, "小狗开心地挥爪") || !strings.Contains(raw, "表情包库") || slices.Contains(names, "sticker.send") {
				t.Errorf("bad initial context: %.250s", last)
			}
			sqltest.WriteNamespaceLoad(t, w, names, "load", "sticker")
		case 2:
			for _, name := range []string{"sticker.list", "sticker.create", "sticker.send", "sticker.update", "sticker.delete"} {
				if !slices.Contains(names, name) {
					t.Error("missing", name)
				}
			}
			sqltest.WriteToolCall(w, "create", "sticker.create", fmt.Sprintf(`{"source":"artifact:%s"}`, photo.Artifact.ID))
		case 3:
			var result struct {
				ID    string
				Token string `json:"embed_token"`
			}
			if json.Unmarshal([]byte(last), &result) != nil || !data.ValidID(result.ID) || result.Token != data.Token(result.ID) || !strings.Contains(last, "好耶") {
				t.Errorf("create receipt: %.250s", last)
			}
			created.Store(result.ID)
			sqltest.WriteToolCall(w, "send", "sticker.send", fmt.Sprintf(`{"sticker_id":%q}`, result.ID))
		case 4:
			if !strings.Contains(last, `"sent":true`) {
				t.Errorf("send receipt: %.250s", last)
			}
			sqltest.WriteDynamicTaskModelResult(w, "送到啦")
		case 5:
			if !strings.Contains(last, "selected_sticker") || !strings.Contains(last, created.Load().(string)) || !strings.Contains(last, "小狗开心地挥爪") {
				t.Errorf("missing selected sticker: %.350s", last)
			}
			sqltest.WriteDynamicTaskModelResult(w, "收到回复")
		case 6:
			if !strings.Contains(last, "sticker_id") || !strings.Contains(last, "好耶") || strings.Contains(last, "[[sticker:") {
				t.Errorf("missing sticker-only input: %.350s", last)
			}
			sqltest.WriteDynamicTaskModelResult(w, "接住啦")
		default:
			t.Error("unexpected chat call")
			sqltest.WriteDynamicTaskModelResult(w, "结束")
		}
	}))
	defer upstream.Close()
	cfg := inference.Config{Endpoint: upstream.URL, Model: "main", Models: []string{"vision"}, ImageInputModels: []string{"vision"}}
	observe := assistant.ImageObservation(roles.Entry(runtimetest.New(inference.New(cfg), nil)), cfg.AcceptsImages, "sticker")
	lib := library(t, s, t.TempDir(), observe)
	rt := sqltest.NewRuntime(s, cfg, nil, nil, nil, nil, tools.WithStickers(lib))
	defs := assistant.Registry{"chat": {Agent: agent.Agent{ID: "chat", Model: agent.Model{Ref: "main"}, Tools: []string{"*"}, Budget: agent.Budget{MaxSteps: 8}}, Skills: []string{"*"}}, "browser": {Agent: agent.Agent{ID: "browser", Model: agent.Model{Ref: "vision", ImageInput: true}}}}
	catalog, err := prompts.Open(t.TempDir())
	sqltest.Require(t, err)
	catalog.Follow(func() prompts.Snapshot { return snapshot })
	rt.SetPromptCatalog(catalog)
	rt.SetAgents(func() assistant.Registry { return defs })
	rt.SetDefinitionResolver(func(ctx context.Context, _ prompts.Snapshot) (context.Context, assistant.Registry, error) {
		return ctx, defs, nil
	})
	worker, stop := context.WithTimeout(ctx, 15*time.Second)
	done := make(chan error, 1)
	go func() { done <- rt.Run(worker) }()
	defer func() { stop(); <-done }()
	user, _, err := lib.Add(ctx, raster(t, 19), nil)
	sqltest.Require(t, err)
	// Bind a fresh snapshot, exactly as an independent pass does on restart.
	goDone := make(chan struct{})
	go func() {
		defer close(goDone)
		lib.Run(quota.Background(worker, nil), rt.ImageObservationContext)
	}()
	defer func() { stop(); <-goDone }()
	for {
		list, err := lib.List(ctx)
		if err != nil || worker.Err() != nil {
			t.Fatal(err, worker.Err(), images.Load())
		}
		if !list[0].Describing {
			if list[0].Title != "好耶" {
				t.Fatal(list)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	turn := func(sub work.Submission) {
		t.Helper()
		sub.SessionID = sid
		item, err := s.Submit(ctx, sub)
		sqltest.Require(t, err)
		for {
			saved, err := s.WorkByID(ctx, sid, item.ID)
			if err != nil || saved.State == "failed" || worker.Err() != nil {
				t.Fatal(saved.State, saved.Error, err, calls.Load(), images.Load())
			}
			if saved.State == "completed" {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	turn(work.Submission{Text: "PRIVATE_CHAT", StickerID: user.ID})
	msgs, err := s.Messages(ctx, sid, 10)
	if err != nil || len(msgs) != 3 || len(msgs[1].Cards) != 1 || msgs[1].Cards[0].ID != created.Load() || msgs[1].Role != "assistant" || msgs[2].Text != "送到啦" {
		t.Fatal(err, msgs)
	}
	turn(work.Submission{Text: "PRIVATE_CHAT", ReplyTo: &chat.ReplyInput{MessageID: msgs[1].ID}, StickerID: user.ID})
	turn(work.Submission{StickerID: user.ID})
	last, err := s.Messages(ctx, sid, 2)
	if err != nil || len(last) != 2 || last[0].Text != data.Token(user.ID) || last[1].Text != "接住啦" || images.Load() != 2 || calls.Load() != 6 {
		t.Fatal(err, last, images.Load(), calls.Load())
	}
}
