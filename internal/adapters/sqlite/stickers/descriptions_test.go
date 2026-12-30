package stickers_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/stickers"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

// Exercise the real scheduler, inbox, checkpoints and model adapter. The local
// server exposes only user content and can hold the first response in flight.
func startStickerChat(t *testing.T, s *sqlite.Store, lib *stickers.Service, gate <-chan struct{}) (<-chan string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	calls := make(chan string, 8)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		var users []string
		for _, m := range q.Messages {
			if m.Role == "user" {
				users = append(users, string(m.Content))
			}
		}
		select {
		case calls <- strings.Join(users, "\n"):
		case <-ctx.Done():
			return
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return
			}
		}
		sqltest.WriteDynamicTaskModelResult(w, "看到了")
	}))
	cfg := inference.Config{Endpoint: backend.URL, Model: "vision", Models: []string{"text"}, ImageInputModels: []string{"vision"}}
	rt := sqltest.NewRuntime(s, cfg, nil, nil, nil, nil, tools.WithStickers(lib), tools.WithModelImageInput(cfg.AcceptsImages))
	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		sqltest.Require(t, <-done)
		backend.Close()
	})
	t.Cleanup(stop)
	return calls, stop
}

func expectCall(t *testing.T, calls <-chan string, timeout time.Duration) string {
	t.Helper()
	select {
	case input := <-calls:
		return input
	case <-time.After(timeout):
		t.Fatal("chat model request missing")
		return ""
	}
}

func stillWaiting(t *testing.T, calls <-chan string) {
	t.Helper()
	select {
	case <-calls:
		t.Fatal("chat ran before the description was ready")
	case <-time.After(120 * time.Millisecond):
	}
}

func awaitState(t *testing.T, s *sqlite.Store, w work.Work, state string) {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for {
		got, err := s.WorkByID(t.Context(), w.SessionID, w.ID)
		sqltest.Require(t, err)
		if got.State == state {
			return
		}
		if got.State == "failed" || time.Now().After(until) {
			t.Fatalf("want %s, got %s: %s", state, got.State, got.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStickerAdmissionWaitsForSentAndQuotedSnapshots(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	lib := library(t, s, t.TempDir(), nil)
	a, _, err := lib.Add(ctx, raster(t, 1), nil)
	sqltest.Require(t, err)
	b, _, err := lib.Add(ctx, raster(t, 2), nil)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, work.Submission{SessionID: sid, StickerID: a.ID, Text: "原话"})
	sqltest.Require(t, err)
	first, err := s.Claim(ctx, "fixture", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, first, "收到", ""))
	history, err := s.Messages(ctx, sid, 5)
	sqltest.Require(t, err)
	source := history[0]
	sub := work.Submission{SessionID: sid, Model: "vision", StickerID: b.ID, ReplyTo: &chat.ReplyInput{MessageID: source.ID, StickerID: a.ID}}
	send, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	w, err := s.Submit(send, sub)
	sqltest.Require(t, err)
	msgs, err := s.Messages(ctx, sid, 1)
	sqltest.Require(t, err)
	m := msgs[0]
	if m.Cards[0].Title != "表情包" || m.Cards[0].Summary != "" || m.ReplyTo.StickerID != a.ID {
		t.Fatal(m)
	}
	api := server.New(s, server.Config{Stickers: lib})
	sqltest.ReadMessageReplySSE(t, ctx, api, sid, m)
	calls, _ := startStickerChat(t, s, lib, nil)
	awaitState(t, s, w, "running")
	stillWaiting(t, calls)
	// Both writes must be able to commit while the chat is waiting.
	sqltest.Require(t, s.DescribeSticker(ctx, data.Record{Sticker: b}, "好困", "小猫趴在桌上", time.Time{}))
	stillWaiting(t, calls)
	sessions, err := s.Sessions(ctx, chat.SessionChat)
	if err != nil || len(sessions) == 0 || sessions[0].LastMessage.Text != data.Label("好困") {
		t.Fatal("stale preview", sessions, err)
	}
	title := "招招手"
	_, err = lib.Update(ctx, a.ID, data.StickerChange{Title: &title})
	sqltest.Require(t, err)
	sqltest.Require(t, s.DescribeSticker(ctx, data.Record{Sticker: a}, "拟用名", "小狗举起前爪", time.Time{}))
	input := expectCall(t, calls, 3*time.Second)
	for _, part := range []string{"招招手", "小狗举起前爪", "好困", "小猫趴在桌上", "selected_sticker"} {
		if !strings.Contains(input, part) {
			t.Fatalf("missing %q in %.600s", part, input)
		}
	}
	if strings.Contains(input, "data:image/") || strings.Contains(input, "[表情包] 表情包") {
		t.Fatal(input)
	}
	awaitState(t, s, w, "completed")
	rename, desc := "新名字", "后改描述"
	_, err = lib.Update(ctx, a.ID, data.StickerChange{Title: &rename, Description: &desc})
	sqltest.Require(t, err)
	sqltest.Require(t, s.DescribeSticker(ctx, data.Record{Sticker: a}, "过期", "过期描述", time.Time{}))
	msgs, err = s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	if len(msgs) != 4 || msgs[0].ID != source.ID || msgs[0].Cards[0].Title != title || msgs[0].Cards[0].Summary != "小狗举起前爪" || msgs[2].ID != m.ID || msgs[2].Seq != m.Seq || msgs[2].Cards[0].Summary != "小猫趴在桌上" || msgs[2].ReplyTo.Summary != data.Label(title) {
		t.Fatal(msgs)
	}
	sqltest.ReadMessageReplySSE(t, ctx, api, sid, msgs[2])
	events, err := s.Events(ctx, sid, m.Seq, 100)
	sqltest.Require(t, err)
	updated := map[string]bool{}
	for _, e := range events {
		if e.Type == "message.updated" && e.WorkID == "" {
			if !bytes.Contains(e.Data, []byte(title)) {
				t.Fatalf("stale update: %s", e.Data)
			}
			updated[sqltest.EventMessage(t, e).ID] = true
		}
	}
	if !updated[source.ID] || !updated[m.ID] {
		t.Fatal(updated)
	}
	hits, err := s.SearchMessages(ctx, title, 10)
	if err != nil || len(hits) != 1 || !strings.Contains(hits[0].Snippet, data.Label(title)) || hits[0].Cards[0].Summary != "小狗举起前爪" {
		t.Fatal(hits, err)
	}
}

func TestStickerTimeoutStaticFrameAndLateCompletion(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	lib := library(t, s, t.TempDir(), nil)
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(256, 128, 768, 384), palette)
	second := image.NewPaletted(image.Rect(0, 0, 1024, 512), palette)
	var raw bytes.Buffer
	sqltest.Require(t, gif.EncodeAll(&raw, &gif.GIF{Config: image.Config{ColorModel: palette, Width: 1024, Height: 512}, Image: []*image.Paletted{first, second}, Delay: []int{5, 5}}))
	v, _, err := lib.Add(ctx, raw.Bytes(), nil)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Model: "vision", StickerID: v.ID})
	sqltest.Require(t, err)
	start := time.Now()
	calls, _ := startStickerChat(t, s, lib, nil)
	input := expectCall(t, calls, 14*time.Second)
	if time.Since(start) < 9*time.Second || strings.Count(input, "data:image/png;base64,") != 1 || !strings.Contains(input, v.ID) {
		t.Fatalf("bad timeout %s: %.240s", time.Since(start), input)
	}
	_, encoded, _ := strings.Cut(input, "data:image/png;base64,")
	encoded, _, _ = strings.Cut(encoded, `"`)
	b, err := base64.StdEncoding.DecodeString(encoded)
	sqltest.Require(t, err)
	img, err := png.Decode(bytes.NewReader(b))
	sqltest.Require(t, err)
	_, _, _, background := img.At(10, 10).RGBA()
	_, _, _, middle := img.At(256, 128).RGBA()
	if img.Bounds().Size() != image.Pt(512, 256) || background != 0 || middle == 0 {
		t.Fatal(img.Bounds(), background, middle)
	}
	awaitState(t, s, w, "completed")
	_, items, _, err := s.Load(ctx, w.ID)
	sqltest.Require(t, err)
	log, err := json.Marshal(items)
	sqltest.Require(t, err)
	if bytes.Contains(log, []byte(encoded)) || !bytes.Contains(log, []byte(data.PreviewType)) {
		t.Fatal("expected only a durable preview reference")
	}
	sqltest.Require(t, s.DescribeSticker(ctx, data.Record{Sticker: v}, "眨眨眼", "眨眼示意", time.Time{}))
	msgs, err := s.Messages(ctx, sid, 10)
	if err != nil || len(msgs) != 2 || msgs[0].Cards[0].Summary != "眨眼示意" {
		t.Fatal(err, msgs)
	}
	_, err = s.Submit(ctx, work.Submission{SessionID: sid, Model: "vision", Text: "继续", ReplyTo: &chat.ReplyInput{MessageID: msgs[0].ID}})
	sqltest.Require(t, err)
	next := expectCall(t, calls, 3*time.Second)
	if !strings.Contains(next, "眨眼示意") || strings.Contains(next, "data:image/") {
		t.Fatalf("late update: %.300s", next)
	}
}

func TestStickerFailedDescriptionUsesSelectedModel(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	lib := library(t, s, t.TempDir(), nil)
	v, _, err := lib.Add(ctx, raster(t, 3), nil)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Model: "text", StickerID: v.ID})
	sqltest.Require(t, err)
	calls, _ := startStickerChat(t, s, lib, nil)
	awaitState(t, s, w, "running")
	for n := range 3 {
		var next time.Time
		if n < 2 {
			next = time.Now().Add(time.Minute)
		}
		sqltest.Require(t, s.DescribeSticker(ctx, data.Record{Sticker: v, Attempts: n}, "", "", next))
		if n < 2 {
			stillWaiting(t, calls)
		}
	}
	text := expectCall(t, calls, 3*time.Second)
	if !strings.Contains(text, "暂无描述") || strings.Contains(text, "data:image/") {
		t.Fatal(text)
	}
	awaitState(t, s, w, "completed")
	msgs, err := s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, work.Submission{SessionID: sid, Model: "vision", StickerID: v.ID, ReplyTo: &chat.ReplyInput{MessageID: msgs[0].ID}})
	sqltest.Require(t, err)
	imageInput := expectCall(t, calls, 3*time.Second)
	if strings.Count(imageInput, "data:image/png") != 1 || !strings.Contains(imageInput, "selected_sticker") {
		t.Fatalf("failed fallback: %.300s", imageInput)
	}
}

func TestStickerInboxInterruptedAndRestored(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chat.SessionInput{Title: "重启恢复", Kind: chat.SessionChat})
	sqltest.Require(t, err)
	sid := session.ID
	home := t.TempDir()
	lib := library(t, s, home, nil)
	v, _, err := lib.Add(ctx, raster(t, 7), nil)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Model: "vision", Text: "第一条"})
	sqltest.Require(t, err)
	gate := make(chan struct{})
	calls, stop := startStickerChat(t, s, lib, gate)
	expectCall(t, calls, 3*time.Second)
	const original = "追加\n原文"
	_, err = s.SubmitWorkInput(ctx, sid, w.ID, "extra", original, v.ID)
	sqltest.Require(t, err)
	close(gate)
	stillWaiting(t, calls)
	before := time.Now()
	stop()
	if time.Since(before) > 2*time.Second {
		t.Fatal("shutdown blocked on description")
	}
	sqltest.Require(t, lib.Close())
	s.Close()
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	t.Cleanup(reopened.Close)
	sqltest.Require(t, reopened.Migrate(ctx))
	_, err = reopened.Pool.ExecContext(ctx, "UPDATE work_executions SET lease_expires_at=utc_now() WHERE work_id=?", w.ID)
	sqltest.Require(t, err)
	lib = library(t, reopened, home, nil)
	calls, _ = startStickerChat(t, reopened, lib, nil)
	stillWaiting(t, calls)
	title, desc := "乐开花", "小鸭笑开了花"
	_, err = lib.Update(ctx, v.ID, data.StickerChange{Title: &title, Description: &desc})
	sqltest.Require(t, err)
	input := expectCall(t, calls, 3*time.Second)
	if !strings.Contains(input, desc) || strings.Count(input, "追加") != 1 || strings.Contains(input, "data:image/") {
		t.Fatalf("restored input: %.300s", input)
	}
	awaitState(t, reopened, w, "completed")
	_, err = reopened.SubmitWorkInput(ctx, sid, w.ID, "extra", original, v.ID)
	sqltest.Require(t, err)
	msgs, err := reopened.Messages(ctx, sid, 10)
	if err != nil || len(msgs) != 3 || msgs[1].Cards[0].Title != title {
		t.Fatal(err, msgs)
	}
}

func TestStickerMixedReplyAndDuplicateCreation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	lib := library(t, s, t.TempDir(), nil)
	a, _, err := lib.Add(ctx, raster(t, 9), nil)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, work.Submission{SessionID: sid, StickerID: a.ID, Text: "看这个"})
	sqltest.Require(t, err)
	source, err := s.Messages(ctx, sid, 1)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, work.Submission{SessionID: sid, StickerID: a.ID, ReplyTo: &chat.ReplyInput{MessageID: source[0].ID}})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "create", time.Minute)
	sqltest.Require(t, err)
	final, _, err := lib.Create(ctx, w, raster(t, 9), false, false, "吃瓜", "抱着西瓜看热闹")
	sqltest.Require(t, err)
	msgs, err := s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	refs := msgs[1].Cards
	if final.ID != a.ID || final.Describing || refs[0].Summary != final.Description || msgs[1].ReplyTo.StickerID != "" || msgs[1].ReplyTo.Summary != "看这个 "+data.Label(final.Title) {
		t.Fatal(final, refs)
	}
	events, err := s.Events(ctx, sid, msgs[1].Seq, 100)
	sqltest.Require(t, err)
	n := 0
	for _, e := range events {
		if e.Type == "message.updated" && sqltest.EventMessage(t, e).ID == msgs[1].ID {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("expected one combined update, got %d", n)
	}
}

func TestStickerInboxFallback(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	lib := library(t, s, t.TempDir(), nil)
	v, _, err := lib.Add(ctx, raster(t, 6), nil)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Model: "vision", Text: "看看"})
	sqltest.Require(t, err)
	gate := make(chan struct{})
	calls, _ := startStickerChat(t, s, lib, gate)
	expectCall(t, calls, 3*time.Second)
	_, err = s.SubmitWorkInput(ctx, sid, w.ID, "append", "", v.ID)
	sqltest.Require(t, err)
	close(gate)
	stillWaiting(t, calls)
	sqltest.Require(t, s.DescribeSticker(ctx, data.Record{Sticker: v}, "", "", time.Time{}))
	input := expectCall(t, calls, 3*time.Second)
	if strings.Count(input, "data:image/png") != 1 || !strings.Contains(input, v.ID) {
		t.Fatalf("inbox fallback: %.300s", input)
	}
	awaitState(t, s, w, "completed")
}
