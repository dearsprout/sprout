package artifacts_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestArtifactConversationRoundTrip(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Reading Practice"})
	sqltest.Require(t, err)
	foreign, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other"})
	sqltest.Require(t, err)
	input, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "Make a reading plan and a blue bookmark"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "artifact-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != input.ID {
		t.Fatalf("claimed unexpected work %s", work.ID)
	}

	picture := image.NewRGBA(image.Rect(0, 0, 640, 320))
	picture.Set(30, 30, color.RGBA{0x20, 0x40, 0xa0, 0xff})
	var pngImage, jpegImage bytes.Buffer
	sqltest.Require(t, png.Encode(&pngImage, picture))
	sqltest.Require(t, jpeg.Encode(&jpegImage, picture, nil))
	var calls atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
			Format string `json:"output_format"`
			Count  int    `json:"n"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil || r.Method != http.MethodPost ||
			r.URL.Path != "/images/generations" || r.Header.Get("Idempotency-Key") == "" ||
			request.Model != "image-fixture" || request.Count != 1 ||
			(request.Prompt != "Blue bookmark" && request.Prompt != "Wrong format") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := pngImage.Bytes()
		if request.Format == "jpeg" || request.Prompt == "Wrong format" {
			body = jpegImage.Bytes()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]string{"b64_json": base64.StdEncoding.EncodeToString(body)},
		}})
	}))
	defer provider.Close()
	images := inference.NewImages(inference.ImageConfig{Protocol: "image_generation", Endpoint: provider.URL + "/images/generations", Model: "image-fixture"})
	worker := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(sqltest.Workspace(t)), toolspkg.WithImageGenerator(images))
	withoutImages := toolspkg.New(s, nil, nil, nil, nil, nil)
	pngCall := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"Blue Bookmark.png","prompt":"Blue bookmark"}`, ID: "png", Name: artifactsdata.GenerateArtifactImage}}
	if got := sqltest.Invoke(withoutImages, ctx, work, pngCall); !strings.Contains(got, "图片生成未配置") {
		t.Fatalf("unset provider = %s", got)
	}
	for _, spec := range withoutImages.Specs(t.Context(), work) {
		if spec.Name == artifactsdata.GenerateArtifactImage {
			t.Fatal("advertised an unconfigured image provider")
		}
	}
	edit := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"Reading Practice.md","old_text":"this week","new_text":"each week"}`, ID: "edit", Name: "artifact.edit"}}
	for _, call := range []rttool.Call{
		rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"Reading Practice.md","content":"Read twice this week."}`, ID: "write", Name: "artifact.write"}},
		edit, edit,
		pngCall, pngCall,
		rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"Blue Bookmark.jpg","prompt":"Blue bookmark"}`, ID: "jpeg", Name: artifactsdata.GenerateArtifactImage}},
	} {
		if got := sqltest.Invoke(worker, ctx, work, call); strings.Contains(got, `"error"`) || (call.Name == artifactsdata.GenerateArtifactImage && (!strings.Contains(got, `"artifact_id":`) || strings.Contains(got, "embed_token"))) {
			t.Fatalf("%s returned %s", call.ID, got)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("image calls=%d, expected one per committed tool invocation", calls.Load())
	}
	conflict := rttool.Call{ToolCall: llm.ToolCall{ID: "duplicate", Name: "artifact.write", Arguments: `{"no_overwrite":true,"path":"Reading Practice.md","content":"overwrite"}`}}
	if got := sqltest.Invoke(worker, ctx, work, conflict); !strings.Contains(got, `"error"`) {
		t.Fatalf("exclusive creation replaced an existing file: %s", got)
	}
	wrongFormat := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"Wrong Format.png","prompt":"Wrong format"}`, ID: "wrong-format", Name: artifactsdata.GenerateArtifactImage}}
	if got := sqltest.Invoke(worker, ctx, work, wrongFormat); !strings.Contains(got, "图片生成失败") || calls.Load() != 3 {
		t.Fatalf("unexpected-raster-format result=%s, calls=%d", got, calls.Load())
	}
	foreignWork := work
	foreignWork.SessionID = foreign.ID
	_, err = s.WriteArtifact(ctx, foreignWork, artifactsdata.ArtifactWrite{Key: "foreign", Signature: common.SHA256Hex([]byte("foreign")), Path: "foreign.md", MediaType: "text/markdown"})
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session write=%v", err)
	}

	choices := []chatdata.QuickReplyOption{{ID: "short", Text: "Short story"}, {ID: "long", Text: "Long story"}}
	sqltest.Require(t, s.FinishWithQuickReplies(ctx, work, "Your plan and bookmark are ready.", choices))
	handler := server.New(s, server.Config{ImageGeneration: images.Available})
	exercise := func(method, route string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "http://localhost"+route, nil))
		if w.Code != expected {
			t.Fatalf("%s %s status=%d body=%q", method, route, w.Code, w.Body.String())
		}
		return w
	}
	const prefix = "/api/v1/sessions/"
	base := prefix + session.ID
	capabilities := exercise("GET", "/api/v1/artifacts/capabilities", 200)
	if strings.TrimSpace(capabilities.Body.String()) != `{"text":{"available":true},"image":{"importAvailable":true,"maxBytes":12582912,"configured":true,"mediaTypes":["image/png","image/jpeg"]},"video":{"importAvailable":true,"generationConfigured":false,"mediaTypes":["video/mp4"],"maxBytes":33554432},"pdf":{"available":false,"mediaTypes":["text/markdown","text/plain"],"maxSourceBytes":65536}}` {
		t.Fatalf("configured capabilities=%s", capabilities.Body.String())
	}
	disabled := httptest.NewRecorder()
	server.New(s, server.Config{}).ServeHTTP(disabled, httptest.NewRequest("GET", "http://localhost/api/v1/artifacts/capabilities", nil))
	if disabled.Code != 200 || strings.TrimSpace(disabled.Body.String()) != `{"text":{"available":true},"image":{"importAvailable":true,"maxBytes":12582912,"configured":false,"mediaTypes":["image/png","image/jpeg"]},"video":{"importAvailable":true,"generationConfigured":false,"mediaTypes":["video/mp4"],"maxBytes":33554432},"pdf":{"available":false,"mediaTypes":["text/markdown","text/plain"],"maxSourceBytes":65536}}` {
		t.Fatalf("unconfigured capabilities=%d %s", disabled.Code, disabled.Body.String())
	}
	w := exercise("GET", base+"/artifacts", 200)
	var listed []artifactsdata.Artifact
	sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &listed))
	if len(listed) != 3 {
		t.Fatalf("artifacts=%+v", listed)
	}
	byName := make(map[string]artifactsdata.Artifact, len(listed))
	for _, item := range listed {
		if item.ID == "" || item.Status != artifactsdata.ArtifactReady || item.ModifiedAt.IsZero() {
			t.Fatalf("metadata=%+v", item)
		}
		byName[item.Name] = item
	}
	note, bookmark, jpg := byName["Reading Practice.md"], byName["Blue Bookmark.png"], byName["Blue Bookmark.jpg"]
	if note.MediaType != "text/markdown" || note.Size != len("Read twice each week.") ||
		bookmark.MediaType != "image/png" || bookmark.Size != pngImage.Len() || jpg.MediaType != "image/jpeg" {
		t.Fatalf("expected Markdown and raster metadata, got %+v", listed)
	}
	w = exercise("GET", base+"/files?path=Reading+Practice.md", 200)
	if w.Body.String() != "Read twice each week." {
		t.Fatalf("legacy file=%q", w.Body.String())
	}
	preview := base + "/artifacts/" + bookmark.ID
	w = exercise("GET", preview+"/content?download=1", 200)
	if w.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") ||
		!bytes.Equal(w.Body.Bytes(), pngImage.Bytes()) {
		t.Fatal("download did not return the original image")
	}
	w = exercise("GET", base+"/artifacts/"+jpg.ID+"/content", 200)
	if w.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(w.Body.Bytes(), jpegImage.Bytes()) {
		t.Fatal("JPEG content did not return the original image")
	}
	w = exercise("GET", preview+"/thumbnail", 200)
	thumb, err := png.DecodeConfig(w.Body)
	sqltest.Require(t, err)
	if thumb.Width != 384 || thumb.Height != 192 || w.Header().Get("ETag") == "" {
		t.Fatalf("thumbnail dimensions=%+v", thumb)
	}
	exercise("GET", base+"/artifacts/"+note.ID+"/thumbnail", 404)
	if got := strings.TrimSpace(exercise("GET", prefix+foreign.ID+"/artifacts", 200).Body.String()); got != "[]" {
		t.Fatalf("foreign artifact list=%s", got)
	}
	exercise("GET", prefix+foreign.ID+"/artifacts/"+bookmark.ID+"/content", 404)
	exercise("DELETE", prefix+foreign.ID+"/artifacts/"+bookmark.ID, 404)

	events, err := s.Events(ctx, session.ID, 0, 200)
	sqltest.Require(t, err)
	var messageEvent chatdata.Event
	updates := 0
	for _, event := range events {
		if event.Type == "artifact.updated" {
			updates++
		}
		if event.Type == "message.created" && sqltest.EventMessage(t, event).Role == "assistant" {
			messageEvent = event
		}
	}
	if updates != 4 || messageEvent.Seq < 1 {
		t.Fatalf("expected four artifact changes and the final message, got %d %+v", updates, messageEvent)
	}
	eventServer := httptest.NewServer(handler)
	defer eventServer.Close()
	streamCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(streamCtx, "GET", eventServer.URL+base+"/events", nil)
	sqltest.Require(t, err)
	response, err := eventServer.Client().Do(request)
	sqltest.Require(t, err)
	defer response.Body.Close()
	scan := bufio.NewScanner(response.Body)
	var stream []chatdata.Event
	for scan.Scan() {
		if !strings.HasPrefix(scan.Text(), "data: ") {
			continue
		}
		var event chatdata.Event
		sqltest.Require(t, json.Unmarshal([]byte(strings.TrimPrefix(scan.Text(), "data: ")), &event))
		if event.Type == "message.created" && sqltest.EventMessage(t, event).Role == "assistant" {
			stream = append(stream, event)
		}
		if event.Seq == messageEvent.Seq {
			break
		}
	}
	cancel()
	if len(stream) != 4 {
		t.Fatal(stream)
	}
	for i, id := range []string{bookmark.ID, jpg.ID, "", note.ID} {
		var sent chatdata.Message
		sqltest.Require(t, json.Unmarshal(stream[i].Data, &sent))
		if id == "" {
			if sent.Text != "Your plan and bookmark are ready." || len(sent.Attachments) != 0 || sent.QuickReplies == nil {
				t.Fatal(stream[i])
			}
		} else if sent.Text != "" || len(sent.Attachments) != 1 || sent.Attachments[0].ID != id || sent.QuickReplies != nil {
			t.Fatal(stream[i])
		}
	}
	exercise("DELETE", preview, 204)
	exercise("DELETE", preview, 204)
	exercise("GET", preview+"/content", 410)
	exercise("GET", preview+"/thumbnail", 410)
	w = exercise("GET", preview, 200)
	var deleted artifactsdata.Artifact
	sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &deleted))
	if deleted.Status != artifactsdata.ArtifactDeleted || deleted.ID != bookmark.ID {
		t.Fatalf("deleted metadata=%+v", deleted)
	}
	events, err = s.Events(ctx, session.ID, messageEvent.Seq, 200)
	sqltest.Require(t, err)
	deletions := 0
	for _, event := range events {
		if event.Type == "artifact.updated" {
			deletions++
		}
	}
	if deletions != 1 {
		t.Fatalf("idempotent delete emitted %d events", deletions)
	}

	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	history, err := reopened.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	result := history[len(history)-1]
	if len(history) != 5 || len(result.Attachments) != 1 || result.Attachments[0].ID != note.ID ||
		!result.Attachments[0].ModifiedAt.Equal(note.ModifiedAt) || history[1].Attachments[0].Status != artifactsdata.ArtifactDeleted {
		t.Fatalf("history after reopen=%+v", result)
	}
	exercise("DELETE", base+"/artifacts/"+note.ID, 204)
	exercise("GET", base+"/files?path=Reading+Practice.md", 404)
	replacement, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "Start a new blank reading plan"})
	sqltest.Require(t, err)
	work, err = s.Claim(ctx, "artifact-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != replacement.ID {
		t.Fatalf("claimed unexpected work %s", work.ID)
	}
	create := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"Reading Practice.md","content":""}`, ID: "new-plan", Name: "artifact.write"}}
	if got := sqltest.Invoke(worker, ctx, work, create); strings.Contains(got, `"error"`) {
		t.Fatalf("write empty replacement=%s", got)
	}
	items, err := s.Artifacts(ctx, session.ID)
	sqltest.Require(t, err)
	if len(items) != 2 {
		t.Fatalf("unexpected artifact list after recreating: %+v", items)
	}
	fresh := items[0]
	if fresh.Path != note.Path || fresh.ID == note.ID || fresh.Size != 0 {
		t.Fatalf("new file at deleted path: %+v", items)
	}
	if response := exercise("GET", base+"/artifacts/"+fresh.ID+"/content", 200); response.Body.Len() != 0 {
		t.Fatalf("empty file returned %q", response.Body.String())
	}
	exercise("GET", base+"/artifacts/"+note.ID+"/content", 410)
	sqltest.Require(t, s.FinishWithQuickReplies(ctx, work, "A new reading plan is ready.", nil))
}

type countingArtifactStore struct {
	*sqlite.Store
	reads int
}

func (s *countingArtifactStore) ArtifactContent(ctx context.Context, sid, id string, thumb bool) (artifactsdata.Artifact, []byte, error) {
	s.reads++
	return s.Store.ArtifactContent(ctx, sid, id, thumb)
}

func TestMediaCacheChecksLiveArtifactBefore304(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "缓存", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "整理文件"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "cache", time.Minute)
	sqltest.Require(t, err)
	var buf bytes.Buffer
	sqltest.Require(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	imageWrite := artifactsdata.ArtifactWrite{Key: "image", Signature: common.SHA256Hex([]byte("original")), Path: "a.png", MediaType: "image/png", Content: buf.Bytes(), Thumbnail: buf.Bytes()}
	img, err := s.WriteArtifact(ctx, work, imageWrite)
	sqltest.Require(t, err)
	imageWrite.Key = "another"
	if _, err = s.WriteArtifact(ctx, work, imageWrite); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("image overwrite", err)
	}
	text := artifactsdata.ArtifactWrite{Key: "text", Signature: common.SHA256Hex([]byte("first")), Path: "a.txt", MediaType: "text/plain", Content: []byte("one")}
	file, err := s.WriteArtifact(ctx, work, text)
	sqltest.Require(t, err)
	tracked := &countingArtifactStore{Store: s}
	h := server.New(tracked, server.Config{})
	get := func(path, etag string, status int, cache string) string {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost/api/v1/sessions/"+session.ID+"/artifacts/"+path, nil)
		req.Header.Set("If-None-Match", etag)
		res := httptest.NewRecorder()
		n := tracked.reads
		h.ServeHTTP(res, req)
		if res.Code != status || cache != "" && (res.Header().Get("Cache-Control") != cache || res.Header().Get("ETag") == "") || status == 304 && (tracked.reads != n || res.Body.Len() != 0) {
			t.Fatalf("%s: %d %v reads=%d", path, res.Code, res.Header(), tracked.reads-n)
		}
		return res.Header().Get("ETag")
	}
	const immutable = "private, max-age=31536000, immutable"
	const latest = "private, no-cache"
	path := file.ID + "/content"
	first := get(path, "", 200, latest)
	get(path, first, 304, latest)
	text.Key, text.Signature, text.Content = "new", common.SHA256Hex([]byte("second")), []byte("two")
	updated, err := s.WriteArtifact(ctx, work, text)
	sqltest.Require(t, err)
	if updated.ID != file.ID || get(path, first, 200, latest) == first {
		t.Fatal("text update reused validator")
	}
	tags := map[string]string{}
	for _, suffix := range []string{"/content", "/thumbnail"} {
		tag := get(img.ID+suffix, "", 200, immutable)
		get(img.ID+suffix, `"other", W/`+tag, 304, immutable)
		tags[suffix] = tag
	}
	if tags["/content"] == tags["/thumbnail"] {
		t.Fatal("original and thumbnail share validator")
	}
	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, img.ID))
	for suffix, tag := range tags {
		get(img.ID+suffix, tag, 410, "")
	}
	sqltest.Require(t, s.Finish(ctx, work, "完成", ""))
	sqltest.Require(t, s.DeleteSession(ctx, session.ID))
	get(path, "*", 404, "")
}
