package chat_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/shared/media"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func replyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{40, 120, 200, 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	sqltest.Require(t, png.Encode(&b, img))
	return b.Bytes()
}

func TestImageReplyAdmissionAndReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "图片引用"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "其他会话"})
	sqltest.Require(t, err)
	importPhoto := func(id string) artifactsdata.ImageImportResult {
		t.Helper()
		result, _, err := s.ImportImage(ctx, id, artifactsdata.ImageImport{RequestID: record.NewID(), Name: "photo.png", AttachToChat: true, Content: replyPNG(t)})
		sqltest.Require(t, err)
		return result
	}
	source := importPhoto(session.ID)
	second := importPhoto(session.ID)
	foreign := importPhoto(other.ID)
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, Title: "可见前缀", SourceSessionID: session.ID, SourceMessageID: source.MessageID})
	sqltest.Require(t, err)
	file, _, err := s.StageUpload(ctx, artifactsdata.UploadInput{RequestID: "file", Name: "a.txt", Content: []byte("hello")})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Attachments: []string{file.ID}})
	sqltest.Require(t, err)
	history, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	fileMessage := history[len(history)-1]
	api := server.New(s, server.Config{Models: []string{"vision"}})
	path := "/api/v1/sessions/" + session.ID + "/messages"
	post := func(route, body string, status int) []byte {
		t.Helper()
		got := sqltest.PCRequest(t, api, "POST", route, body, status)
		if status == 404 && !strings.Contains(string(got), "reply_source_not_found") {
			t.Fatalf("ambiguous missing source: %s", got)
		}
		return got
	}
	body := func(id, msg, artifact, extra string) string {
		return fmt.Sprintf(`{"id":%q,"text":"1. 这个是啥\n2. 好看吗","replyTo":{"messageId":%q,"artifactId":%q%s}}`, id, msg, artifact, extra)
	}
	valid := func(id, extra string) string { return body(id, source.MessageID, source.Artifact.ID, extra) }
	post(path, body("invalid", "", source.Artifact.ID, ""), 400)
	post(path, body("invalid", source.MessageID, "", ""), 400)
	post(path, `{"id":"invalid","text":"看看","replyTo":null}`, 400)
	post(path, valid("invalid", `,"points":null`), 400)
	for _, p := range []string{`{"x":1}`, `{"y":0}`, `{"x":null,"y":1}`, `{"x":-0.1,"y":1}`, `{"x":0,"y":1.1}`, `{"x":1e500,"y":0}`, `{"x":"0.5","y":0}`, `null`} {
		post(path, valid("invalid", `,"points":[`+p+`]`), 400)
	}
	points := strings.Repeat(`{"x":0,"y":1},`, 20)
	post(path, valid("invalid", `,"points":[`+points+`{"x":1,"y":0}]`), 400)
	post(path, strings.Replace(valid("invalid", ""), `"text":`, `"targetWorkId":"active","text":`, 1), 400)
	post(path, body("invalid", foreign.MessageID, foreign.Artifact.ID, ""), 404)
	post(path, body("invalid", source.MessageID, foreign.Artifact.ID, ""), 404)
	post(path, body("invalid", source.MessageID, second.Artifact.ID, ""), 404)
	post(path, body("invalid", fileMessage.ID, fileMessage.Attachments[0].ID, ""), 404)
	post("/api/v1/sessions/"+fork.ID+"/messages", valid("invalid", ""), 404)
	for _, x := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, ReplyTo: &chatdata.ReplyInput{MessageID: source.MessageID, ReplyImage: &chatdata.ReplyImage{ArtifactID: source.Artifact.ID, Points: []chatdata.ImagePoint{{X: x}}}}})
		if !errors.Is(err, record.ErrInvalid) {
			t.Fatalf("accepted non-finite coordinate %g: %v", x, err)
		}
	}
	var persisted int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE work_id='invalid'").Scan(&persisted))
	if persisted != 0 {
		t.Fatal("invalid request escaped admission rollback")
	}

	const markers = `,"points":[{"x":0.62,"y":0.41},{"x":0,"y":1}]`
	request := valid("marked", strings.Replace(markers, `"x":0.62`, `"x":0.62,"label":"fake"`, 1))
	var accepted workdata.Work
	sqltest.Require(t, json.Unmarshal(post(path, request, 202), &accepted))
	want := &chatdata.ReplyImage{ArtifactID: source.Artifact.ID, Points: []chatdata.ImagePoint{{X: 0.62, Y: 0.41}, {X: 0, Y: 1}}}
	if !reflect.DeepEqual(accepted.ReplyTo.ReplyImage, want) {
		t.Fatalf("work: %+v", accepted)
	}
	post(path, request, 202)
	post(path, valid("marked", ""), 409)
	post(path, valid("marked", strings.Replace(markers, "0.62", "0.6", 1)), 409)
	post(path, body("marked", source.MessageID, second.Artifact.ID, markers), 409)
	post(path, valid("marked", `,"points":[{"x":0,"y":1},{"x":0.62,"y":0.41}]`), 409)
	post(path, valid("plain", ""), 202)
	post(path, valid("plain", `,"points":[]`), 202)
	post(path, valid("twenty", `,"points":[`+strings.TrimSuffix(points, ",")+`]`), 202)
	post(path, fmt.Sprintf(`{"id":"text","text":"继续","replyTo":{"messageId":%q}}`, source.MessageID), 202)

	history, err = s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(history) != 7 {
		t.Fatalf("duplicate message or failed admission: %+v", history)
	}
	reply := history[3]
	check := func(m chatdata.Message) {
		t.Helper()
		if m.Text != "1. 这个是啥\n2. 好看吗" || len(m.Attachments) != 0 || m.ReplyTo == nil ||
			m.ReplyTo.MessageID != source.MessageID || m.ReplyTo.Summary != "" ||
			!reflect.DeepEqual(m.ReplyTo.ReplyImage, want) {
			t.Fatalf("image reference: %+v", m)
		}
	}
	check(reply)
	for _, query := range []string{"", "?around=" + reply.ID + "&limit=1"} {
		raw := sqltest.PCRequest(t, api, "GET", path+query, "", 200)
		var messages []chatdata.Message
		sqltest.Require(t, json.Unmarshal(raw, &messages))
		if !bytes.Contains(raw, []byte(`"artifactId":"`+source.Artifact.ID+`","points":[{"x":0.62,"y":0.41},{"x":0,"y":1}]`)) {
			t.Fatalf("wire: %s", raw)
		}
		if query == "" {
			check(messages[3])
		} else {
			check(messages[0])
		}
	}
	sqltest.ReadMessageReplySSE(t, ctx, api, session.ID, reply)
	raw := sqltest.PCRequest(t, api, "GET", path+"?limit=1", "", 200)
	if bytes.Contains(raw, []byte("artifactId")) || bytes.Contains(raw, []byte("points")) {
		t.Fatalf("text-only reply contains image fields: %s", raw)
	}

	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, source.Artifact.ID))
	post(path, valid("deleted", ""), 404)
	post(path, request, 202)
	ref, _, err := s.MessageReplyContext(ctx, accepted)
	sqltest.Require(t, err)
	if ref.ReplyImage != nil {
		t.Fatal("deleted image still available for inference")
	}
	sqltest.Require(t, s.DeleteMessage(ctx, session.ID, second.MessageID))
	post(path, body("deleted", second.MessageID, second.Artifact.ID, ""), 404)
}

type replyImageGenerator []byte

func (replyImageGenerator) ImageProtocol(context.Context) string { return "image_generation" }

func (g replyImageGenerator) GenerateImage(context.Context, media.ImageRequest) ([]byte, error) {
	return g, nil
}

type replyModelRequest struct {
	Messages []struct {
		Role    string
		Content json.RawMessage
	}
}

func (r replyModelRequest) inputs(t *testing.T) (string, [][]byte) {
	t.Helper()
	var text strings.Builder
	var images [][]byte
	for _, m := range r.Messages {
		if m.Role != "user" {
			continue
		}
		var plain string
		if json.Unmarshal(m.Content, &plain) == nil {
			text.WriteString(plain)
			continue
		}
		var parts []struct {
			Type, Text string
			Image      struct{ URL string } `json:"image_url"`
		}
		sqltest.Require(t, json.Unmarshal(m.Content, &parts))
		for _, p := range parts {
			text.WriteString(p.Text)
			if p.Type == "image_url" {
				raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimPrefix(p.Image.URL, "data:image/png;base64,"), "data:image/jpeg;base64,"))
				sqltest.Require(t, err)
				images = append(images, raw)
			}
		}
	}
	return text.String(), images
}

// Capture only local fixture requests, including the next turn's history.
func captureReplyInputs(t *testing.T, s *sqlite.Store, sessionID string, vision bool) func(string) (string, [][]byte) {
	t.Helper()
	ctx := t.Context()
	requests := make(chan replyModelRequest, 4)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request replyModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid body", 400)
			return
		}
		select {
		case requests <- request:
		default:
			t.Error("unexpected model request")
		}
		sqltest.WriteDynamicTaskModelResult(w, "已收到")
	}))
	t.Cleanup(provider.Close)
	config := inference.Config{Endpoint: provider.URL, Model: "fixture"}
	runtime := sqltest.NewRuntime(s, config, nil, nil, nil, nil, toolspkg.WithModelImageInput(func(id string) bool { return vision && id == "fixture" }))
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runtime.Run(workerCtx) }()
	t.Cleanup(func() { cancel(); sqltest.Require(t, <-done) })
	api := server.New(s, server.Config{Models: []string{"fixture"}})
	path := "/api/v1/sessions/" + sessionID + "/messages"
	return func(body string) (string, [][]byte) {
		t.Helper()
		var work workdata.Work
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "POST", path, body, 202), &work))
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			current, err := s.WorkByID(ctx, sessionID, work.ID)
			sqltest.Require(t, err)
			if current.State == "failed" {
				t.Fatalf("model input failed: %s", current.Error)
			}
			if current.State == "completed" {
				select {
				case req := <-requests:
					return req.inputs(t)
				default:
					t.Fatal("no model request")
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("no completed model input")
		return "", nil
	}
}

func TestImageReplyModelInput(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		assistant, marked, vision bool
	}{
		{"original", false, false, true},
		{"numbered", false, true, true},
		{"generated", true, true, true},
		{"text-only", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "图片讨论"})
			sqltest.Require(t, err)
			original := replyPNG(t)
			if tc.assistant {
				_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "画一张图"})
				sqltest.Require(t, err)
				work, err := s.Claim(ctx, "generate", time.Minute)
				sqltest.Require(t, err)
				reg := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(sqltest.Workspace(t)), toolspkg.WithImageGenerator(replyImageGenerator(original)))
				result := sqltest.Invoke(reg, ctx, work, tool.Call{ToolCall: llm.ToolCall{ID: "picture", Name: artifactsdata.GenerateArtifactImage, Arguments: `{"path":"art/天空.png","prompt":"蓝天"}`}})
				if strings.Contains(result, `"error"`) {
					t.Fatal(result)
				}
				sqltest.Require(t, s.Finish(ctx, work, "", ""))
			} else {
				_, _, err := s.ImportImage(ctx, session.ID, artifactsdata.ImageImport{RequestID: "only-image", Name: "sky.png", Content: original, AttachToChat: true})
				sqltest.Require(t, err)
			}
			before, err := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			source := before[len(before)-1]
			if len(source.Attachments) != 1 || tc.assistant != (source.Role == "assistant") {
				t.Fatalf("invalid source: %+v", source)
			}
			photo := source.Attachments[0]
			send := captureReplyInputs(t, s, session.ID, tc.vision)
			points := ""
			if tc.marked {
				points = `,"points":[{"x":0.25,"y":0.5},{"x":0.75,"y":0.25}]`
			}
			message := fmt.Sprintf(`{"id":"question","text":"1. 这个是啥\n2. 那个呢","replyTo":{"messageId":%q,"artifactId":%q%s}}`, source.ID, photo.ID, points)
			text, images := send(message)
			check := func(text string) {
				t.Helper()
				want := []string{"1. 这个是啥\n2. 那个呢", source.ID, photo.Path, "artifact:" + photo.ID}
				if tc.marked {
					want = append(want, "编号圆点是用户标注", "原图中没有", "1. 横向 25.00%，纵向 50.00%", "2. 横向 75.00%，纵向 25.00%")
				}
				for _, v := range want {
					if !strings.Contains(text, v) {
						t.Fatalf("missing %q from %s", v, text)
					}
				}
			}
			check(text)
			if !tc.vision {
				if len(images) != 0 || !strings.Contains(text, "读取路径 artifact:"+photo.ID) {
					t.Fatalf("text-only fallback: %s, images=%d", text, len(images))
				}
			} else {
				if len(images) != 1 {
					t.Fatalf("expected just the referenced image, got %d: %s", len(images), text)
				}
				if tc.marked {
					assertReplyMarkers(t, images[0])
				} else if !bytes.Equal(images[0], original) || strings.Contains(text, "编号圆点") {
					t.Fatal("unmarked reply changed the original image or mentioned markers")
				}
			}
			later, again := send(`{"text":"继续"}`)
			check(later)
			if len(again) != 0 {
				t.Fatalf("repeated %d images in history", len(again))
			}
			artifacts, err := s.Artifacts(ctx, session.ID)
			sqltest.Require(t, err)
			_, stored, err := s.ArtifactContent(ctx, session.ID, photo.ID, false)
			sqltest.Require(t, err)
			all, err := s.Messages(ctx, session.ID, 20)
			sqltest.Require(t, err)
			if len(artifacts) != 1 || !bytes.Equal(stored, original) {
				t.Fatal("marked copy replaced original or entered the library")
			}
			for _, m := range all[len(before):] {
				if len(m.Attachments) != 0 {
					t.Fatalf("model copy published: %+v", m)
				}
			}
			_, items, _, err := s.Load(ctx, "question")
			sqltest.Require(t, err)
			for _, it := range items {
				if len(it.Images) > 0 {
					t.Fatal("derived image persisted in run log")
				}
			}
		})
	}
}

func assertReplyMarkers(t *testing.T, data []byte) {
	t.Helper()
	decoded, err := png.Decode(bytes.NewReader(data))
	sqltest.Require(t, err)
	if decoded.Bounds() != image.Rect(0, 0, 640, 360) {
		t.Fatal(decoded.Bounds())
	}
	for _, p := range []image.Point{{160, 180}, {479, 90}} {
		var ink, stroke, glyph int
		for y := -14; y <= 14; y++ {
			for x := -14; x <= 14; x++ {
				c := color.RGBAModel.Convert(decoded.At(p.X+x, p.Y+y)).(color.RGBA)
				switch c {
				case (color.RGBA{0, 0, 0, 255}):
					ink++
				case (color.RGBA{255, 255, 255, 255}):
					if x*x+y*y < 100 {
						glyph++
					} else {
						stroke++
					}
				}
			}
		}
		if ink < 150 || stroke < 60 || glyph < 5 {
			t.Fatalf("marker at %v: black=%d, border=%d, text=%d", p, ink, stroke, glyph)
		}
	}
	if got := color.RGBAModel.Convert(decoded.At(330, 220)); got != (color.RGBA{40, 120, 200, 255}) {
		t.Fatal("unmarked pixel changed", got)
	}
}
