package stickers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	"github.com/dearsprout/sprout/internal/features/stickers"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func raster(t *testing.T, seed byte) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 36, 32))
	img.SetNRGBA(3, 5, color.NRGBA{seed, 127, 1, 255})
	var b bytes.Buffer
	sqltest.Require(t, png.Encode(&b, img))
	return b.Bytes()
}

func library(t *testing.T, s *sqlite.Store, home string, observe stickers.Observer) *stickers.Service {
	t.Helper()
	lib, err := stickers.New(t.Context(), home, s, observe, nil)
	sqltest.Require(t, err)
	t.Cleanup(func() { lib.Close() })
	return lib
}

func TestStickerReset(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	_, err := s.Submit(ctx, work.Submission{SessionID: sid, Text: "保留原话"})
	sqltest.Require(t, err)
	check := func(want, n int) {
		var version, tables, fks int
		sqltest.Require(t, s.Pool.QueryRow(`SELECT user_version,(SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('stickers','work_input_stickers')),(SELECT count(*) FROM pragma_foreign_key_check) FROM pragma_user_version`).Scan(&version, &tables, &fks))
		if version != want || tables != n || fks != 0 {
			t.Fatal(version, tables, fks)
		}
		msgs, err := s.Messages(ctx, sid, 10)
		if err != nil || len(msgs) != 1 || msgs[0].Text != "保留原话" {
			t.Fatal(err, msgs)
		}
	}
	sqltest.Require(t, s.Migrate(ctx))
	check(common.SchemaVersion, 2)
	home := t.TempDir()
	lib := library(t, s, home, nil)
	v, created, err := lib.Add(ctx, raster(t, 1), nil)
	if err != nil || !created || !v.Describing {
		t.Fatal(v, err)
	}
	sqltest.Require(t, lib.Delete(ctx, v.ID))
	if _, err = lib.Content(ctx, v.ID); !errors.Is(err, data.ErrNotFound) {
		t.Fatal(err)
	}
	sqltest.Require(t, lib.Close())
	for _, orphan := range []string{strings.Repeat("0", 64), ".pending-123"} {
		sqltest.Require(t, os.WriteFile(filepath.Join(home, "stickers", orphan), []byte("partial"), 0600))
	}
	lib = library(t, s, home, nil)
	hashes, err := s.StickerHashes(ctx)
	sqltest.Require(t, err)
	files, err := os.ReadDir(filepath.Join(home, "stickers"))
	if err != nil || len(files) != len(hashes) {
		t.Fatal("orphan cleanup", err, files)
	}
	for _, file := range files {
		if _, known := hashes[file.Name()]; !known {
			t.Fatal("orphan retained", file.Name())
		}
	}
	restored, created, err := lib.Add(ctx, raster(t, 1), nil)
	if err != nil || created || restored.ID != v.ID || !restored.Favorite {
		t.Fatal(err, restored)
	}
	sqltest.Require(t, s.ResetUserState(ctx))
	var count int
	sqltest.Require(t, s.Pool.QueryRow("SELECT count(*) FROM stickers").Scan(&count))
	if count != 0 {
		t.Fatal("reset left records")
	}
}

func TestHTTPStickerAdmissionAndReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	lib := library(t, s, t.TempDir(), nil)
	api := server.New(s, server.Config{Stickers: lib, Models: []string{"fixture"}})
	const base = "/api/v1/stickers"
	request := func(method, path, body string, status int) string {
		t.Helper()
		return string(sqltest.PCRequest(t, api, method, path, body, status))
	}
	upload := func(seed byte, want int) data.Sticker {
		t.Helper()
		r := httptest.NewRequest("POST", "http://localhost"+base, bytes.NewReader(raster(t, seed)))
		r.Header.Set("Content-Type", "image/png")
		resp := httptest.NewRecorder()
		api.ServeHTTP(resp, r)
		if resp.Code != want {
			t.Fatal(resp.Code, resp.Body)
		}
		var v data.Sticker
		sqltest.Require(t, json.Unmarshal(resp.Body.Bytes(), &v))
		return v
	}
	u := upload(1, 201)
	if !u.Describing || u.CreatedBy != "user" || !u.Favorite || !data.ValidID(u.ID) {
		t.Fatal(u)
	}
	url := base + "/" + u.ID
	request("PATCH", url, `{"favorite":false,"title":"捧腹大笑","description":"小狗笑得打滚，适合回复笑话。"}`, 200)
	v := upload(1, 200)
	if v.ID != u.ID || v.Describing || !v.Favorite || v.Title != "捧腹大笑" {
		t.Fatal(v)
	}
	photo, _, err := s.ImportImage(ctx, sid, artifacts.ImageImport{RequestID: record.NewID(), Name: "测试.png", Content: raster(t, 2)})
	sqltest.Require(t, err)
	src := fmt.Sprintf(`{"sessionId":%q,"artifactId":%q}`, sid, photo.Artifact.ID)
	request("POST", base, strings.Replace(src, sid, "foreign", 1), 404)
	var other data.Sticker
	sqltest.Require(t, json.Unmarshal([]byte(request("POST", base, src, 201)), &other))
	sqltest.Require(t, s.DeleteArtifact(ctx, sid, photo.Artifact.ID))
	request("POST", base, src, 404)
	if list := request("GET", base, "", 200); strings.Index(list, other.ID) > strings.Index(list, v.ID) {
		t.Fatal(list)
	}
	path := "/api/v1/sessions/" + sid + "/messages"
	post := func(body string, want int) string { t.Helper(); return request("POST", path, body, want) }
	body := fmt.Sprintf(`{"id":"first","stickerId":%q}`, v.ID)
	post(body, 202)
	post(body, 202)
	post(strings.Replace(body, v.ID, other.ID, 1), 409)
	post(fmt.Sprintf(`{"id":"bad","stickerId":%q,"attachments":["upl_%s"]}`, v.ID, record.NewID()), 400)
	messages, err := s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != data.Token(v.ID) || len(messages[0].Cards) != 1 || messages[0].Cards[0].Summary != v.Description {
		t.Fatal(messages)
	}
	source := messages[0]
	sqltest.ReadMessageReplySSE(t, ctx, api, sid, source)
	for _, resp := range []string{request("GET", path+"?around="+source.ID+"&limit=1", "", 200), request("GET", path, "", 200)} {
		if !strings.Contains(resp, `"kind":"sticker"`) || !strings.Contains(resp, data.Token(v.ID)) {
			t.Fatal(resp)
		}
	}
	_, err = s.SetMessageReaction(ctx, sid, source.ID, "👍")
	sqltest.Require(t, err)
	quote := fmt.Sprintf(`{"id":"quote","text":"好笑","replyTo":{"messageId":%q}}`, source.ID)
	post(quote, 202)
	post(fmt.Sprintf(`{"text":"测试","replyTo":{"stickerId":%q}}`, v.ID), 400)
	post(fmt.Sprintf(`{"text":"测试","replyTo":{"messageId":%q,"stickerId":null}}`, source.ID), 400)
	post(fmt.Sprintf(`{"text":"测试","replyTo":{"messageId":%q,"stickerId":%q,"widgetId":%q}}`, source.ID, v.ID, other.ID), 400)
	latest, err := s.Messages(ctx, sid, 1)
	if err != nil || latest[0].ReplyTo == nil || latest[0].ReplyTo.StickerID != v.ID {
		t.Fatal(err, latest)
	}
	target := fmt.Sprintf(`{"id":"more","stickerId":%q,"targetWorkId":"first"}`, v.ID)
	post(target, 202)
	post(target, 202)
	post(strings.Replace(target, v.ID, other.ID, 1), 409)
	active, err := s.WorkByID(ctx, sid, "first")
	sqltest.Require(t, err)
	inputs, err := s.WorkInputs(ctx, active, 0)
	if err != nil || len(inputs) != 1 || !strings.Contains(inputs[0].Text, `"sticker_id":"`+v.ID) || strings.Contains(inputs[0].Text, "[[sticker:") {
		t.Fatal(err, inputs)
	}
	first := fmt.Sprintf(`{"requestId":"side","stickerId":%q}`, v.ID)
	side := "/api/v1/sessions/new/first-message"
	if out := request("POST", side, first, 202); !strings.Contains(out, data.Label(v.Title)) {
		t.Fatal(out)
	}
	request("POST", side, first, 202)
	request("POST", side, strings.Replace(first, v.ID, other.ID, 1), 409)
	request("DELETE", url, "", 204)
	if strings.Contains(request("GET", base, "", 200), v.ID) {
		t.Fatal("deleted listed")
	}
	if resp := post(strings.Replace(body, "first", "gone", 1), 404); !strings.Contains(resp, "sticker_not_found") {
		t.Fatal(resp)
	}
	for _, resp := range []string{
		post(strings.Replace(target, "more", "new-input", 1), 404),
		request("POST", "/api/v1/sessions/another/first-message", strings.Replace(first, "side", "another-first", 1), 404),
	} {
		if !strings.Contains(resp, "sticker_not_found") {
			t.Fatal(resp)
		}
	}
	post(body, 202)
	original := request("GET", url+"/content", "", 200)
	if _, err := png.Decode(strings.NewReader(original)); err != nil {
		t.Fatal(err)
	}
	resp := sqltest.ReadingRequest(ctx, api, "HEAD", url+"/content", "")
	tag := resp.Header().Get("ETag")
	if resp.Code != 200 || resp.Body.Len() != 0 || tag == "" || resp.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatal(resp.Code, resp.Header())
	}
	get := httptest.NewRequest("GET", "http://localhost"+url+"/content", nil)
	get.Header.Set("If-None-Match", tag)
	cached := httptest.NewRecorder()
	api.ServeHTTP(cached, get)
	if cached.Code != 304 {
		t.Fatal(cached.Code)
	}
	sqltest.Require(t, s.DeleteMessage(ctx, sid, source.ID))
	post(strings.Replace(quote, `"quote"`, `"deleted"`, 1), 404)
}

func TestAssistantPlacementsReferencesAndText(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	var called int
	lib := library(t, s, t.TempDir(), func(_ context.Context, inspection bool, q observation.Task) (string, error) {
		called++
		if !inspection || q.Thinking != llm.ThinkingDisabled || len(q.Input) != 1 || len(q.Input[0].Images) != 1 || q.Input[0].Images[0].Width > 512 || q.Prompt == "" || len(q.Proposals) != 0 {
			t.Error("invalid description inference")
		}
		return `{"title":"收到啦","description":"点头表示收到。" }`, nil
	})
	_, err := s.Submit(ctx, work.Submission{SessionID: sid, Text: "试试表情包"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "stickers", time.Minute)
	sqltest.Require(t, err)
	var all []data.Sticker
	for i := range 6 {
		title, desc := fmt.Sprintf("开心%d", i), "开心的小猫"
		if i == 0 {
			title, desc = "", ""
		}
		v, _, err := lib.Create(ctx, w, raster(t, byte(i)), false, false, title, desc)
		if err != nil || v.Favorite || v.CreatedBy != "assistant" || v.Describing {
			t.Fatal(err, v)
		}
		all = append(all, v)
	}
	if called != 1 || all[0].Title != "收到啦" {
		t.Fatal(called, all)
	}
	sqltest.Require(t, lib.Send(ctx, w, all[0].ID))
	sqltest.Require(t, lib.Send(ctx, w, all[0].ID))
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO web_push_subscriptions(subscription_id,endpoint,subscription_json,is_enabled) VALUES('test','https://push.example.org/test','{}',1)`)
	sqltest.Require(t, err)
	text := "看这里[[sticker:bad]]" + data.Token(record.NewID())
	for _, v := range all {
		text += data.Token(v.ID)
	}
	sqltest.Require(t, s.Finish(ctx, w, text, ""))
	messages, err := s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	if len(messages) != 3 || messages[1].Text != data.Token(all[0].ID) || len(messages[2].Cards) != 4 || strings.Count(messages[2].Text, "[[sticker:") != 4 || !strings.HasSuffix(messages[2].Text, data.Label(all[5].Title)) {
		t.Fatal(messages)
	}
	final := messages[2]
	sqltest.ReadMessageReplySSE(t, ctx, server.New(s, server.Config{Stickers: lib}), sid, final)
	label := data.Label(all[2].Title)
	plain := func(text string) {
		t.Helper()
		if strings.Contains(text, "[[sticker:") || !strings.Contains(text, label) {
			t.Fatal(text)
		}
	}
	found, err := s.SearchMessages(ctx, all[2].Title, 20)
	if err != nil || len(found) != 1 || len(found[0].Cards) != 4 {
		t.Fatal(err, found)
	}
	plain(found[0].Snippet)
	sessions, err := s.Sessions(ctx, chat.SessionChat)
	sqltest.Require(t, err)
	plain(sessions[0].LastMessage.Text)
	history, err := s.MemoryMessages(ctx, memorydata.MemoryWindow{Session: sid})
	sqltest.Require(t, err)
	plain(history[len(history)-1].Text)
	fork, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Mode: chat.SessionFork, SourceSessionID: sid, SourceMessageID: final.ID})
	sqltest.Require(t, err)
	inherited, err := s.Messages(ctx, fork.ID, 1)
	sqltest.Require(t, err)
	plain(inherited[0].Text)
	for _, ref := range inherited[0].Cards {
		if ref.Kind == "sticker" {
			t.Fatal("inherited text already names the sticker", ref)
		}
	}
	first, err := s.Submit(ctx, work.Submission{SessionID: fork.ID, ID: "fork-sticker", StickerID: all[0].ID})
	sqltest.Require(t, err)
	mine, err := s.Messages(ctx, fork.ID, 1)
	sqltest.Require(t, err)
	quoted, err := s.Submit(ctx, work.Submission{SessionID: fork.ID, ID: "fork-reply", Text: "这个", ReplyTo: &chat.ReplyInput{MessageID: mine[len(mine)-1].ID, StickerID: all[0].ID}})
	if err != nil || first.ID == quoted.ID {
		t.Fatal("a sticker can be quoted in any chat", err)
	}
	push := sqlite.WebPushOutbox{Store: s}
	now := time.Now().Add(time.Second)
	row, ok, err := push.ClaimNotification(ctx, now)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	prepared, ok, err := push.PrepareNotification(ctx, row, now)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	plain(prepared.Content.Text)
	model := work.ConversationHistory(messages)
	plain(model[2].Text())
	compressed := work.ConversationHistory(append(messages, make([]chat.Message, work.RecentMessages)...))
	plain(compressed[0].Text())
	if len(model[2].Images) != 0 || !strings.Contains(model[2].Text(), "sticker_id") {
		t.Fatal(model[2].Text())
	}
	q := work.Submission{SessionID: sid, ID: "selected", Text: "这个", ReplyTo: &chat.ReplyInput{MessageID: final.ID, StickerID: all[2].ID}}
	reply, err := s.Submit(ctx, q)
	sqltest.Require(t, err)
	context, body, err := s.MessageReplyContext(ctx, reply)
	if err != nil || context.StickerID != all[2].ID || len(context.Stickers) != 1 || context.Summary != label {
		t.Fatal(err, context)
	}
	plain(body)
	q.ReplyTo.StickerID = all[3].ID
	if _, err = s.Submit(ctx, q); !errors.Is(err, record.ErrConflict) {
		t.Fatal(err)
	}
	q.ID, q.ReplyTo.StickerID = "wrong", all[0].ID
	if _, err = s.Submit(ctx, q); !errors.Is(err, chat.ErrReplySourceNotFound) {
		t.Fatal(err)
	}
	q.ReplyTo.ReplyImage = &chat.ReplyImage{ArtifactID: "x"}
	if _, err = s.Submit(ctx, q); !errors.Is(err, record.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestDescriptionPauseRestartFailure(t *testing.T) {
	s, ctx := sqltest.Database(t)
	home := t.TempDir()
	var calls atomic.Int32
	observe := func(ctx context.Context, _ bool, q observation.Task) (string, error) {
		n := calls.Add(1)
		if n == 1 {
			return "", quota.Suspend(ctx, "fake")
		}
		return "invalid json", nil
	}
	first := library(t, s, home, observe)
	v, _, err := first.Add(ctx, raster(t, 9), nil)
	sqltest.Require(t, err)
	if !v.Describing || calls.Load() != 0 {
		t.Fatal(v, calls.Load())
	}
	run := func(lib *stickers.Service, attempts int, paused bool) {
		t.Helper()
		bg, stop := context.WithTimeout(ctx, 4*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			lib.Run(quota.Background(bg, nil), func(ctx context.Context) (context.Context, error) { return ctx, nil })
		}()
		defer func() { stop(); <-done }()
		for {
			var count int
			var pending bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT attempt_count,is_describing FROM stickers WHERE sticker_id=?", v.ID).Scan(&count, &pending))
			if (paused && calls.Load() > 0 || !paused && count == attempts) && pending == (attempts < 3) {
				break
			}
			if bg.Err() != nil {
				t.Fatal(count, pending, calls.Load())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	sqltest.Require(t, first.Close())
	for n := 0; n <= 3; n++ {
		next := library(t, s, home, observe)
		_, err = s.Pool.ExecContext(ctx, "UPDATE stickers SET next_attempt_at=NULL")
		sqltest.Require(t, err)
		run(next, n, n == 0)
		sqltest.Require(t, next.Close())
	}
	got, err := s.StickerContent(ctx, v.ID)
	if err != nil || got.Describing || got.Title != "表情包" || calls.Load() != 4 {
		t.Fatal(got, calls.Load(), err)
	}
	if _, err = s.NextSticker(ctx); !errors.Is(err, data.ErrNotFound) {
		t.Fatal(err)
	}
}
