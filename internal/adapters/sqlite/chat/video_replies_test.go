package chat_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestVideoReplyAdmissionAndReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "视频回复"})
	sqltest.Require(t, err)
	clip, err := os.ReadFile("../../../shared/media/testdata/clip.mp4")
	sqltest.Require(t, err)
	source, _, err := s.ImportVideo(ctx, session.ID, artifactsdata.VideoImport{
		RequestID: "clip", Name: "clip.mp4", Content: clip, Caption: "原视频", AttachToChat: true})
	sqltest.Require(t, err)
	photo, _, err := s.ImportImage(ctx, session.ID, artifactsdata.ImageImport{
		RequestID: "photo", Name: "photo.png", Content: replyPNG(t), AttachToChat: true})
	sqltest.Require(t, err)
	unknown, _, err := s.ImportVideo(ctx, session.ID, artifactsdata.VideoImport{
		RequestID: "unknown", Name: "unknown.mp4", Content: bytes.Replace(clip, []byte("mvhd"), []byte("free"), 1), AttachToChat: true})
	sqltest.Require(t, err)
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork,
		SourceSessionID: session.ID, SourceMessageID: source.MessageID, Title: "分叉"})
	sqltest.Require(t, err)
	api := server.New(s, server.Config{Models: []string{"fixture"}})
	path := "/api/v1/sessions/" + session.ID + "/messages"
	post := func(id, message, artifact, extra string, status int) []byte {
		t.Helper()
		body := fmt.Sprintf(`{"id":%q,"text":"1. 结尾\n2. 开头","replyTo":{"messageId":%q,"artifactId":%q%s}}`, id, message, artifact, extra)
		raw := sqltest.PCRequest(t, api, "POST", path, body, status)
		if status == 400 && !bytes.Contains(raw, []byte(chatdata.ErrInvalidReplyImage.Error())) {
			t.Fatalf("wrong annotation error: %s", raw)
		}
		if status == 404 && !bytes.Contains(raw, []byte("reply_source_not_found")) {
			t.Fatalf("wrong source error: %s", raw)
		}
		return raw
	}
	video := func(id, extra string, status int) []byte {
		t.Helper()
		return post(id, source.MessageID, source.Artifact.ID, extra, status)
	}
	for _, extra := range []string{
		`,"points":[{"x":0,"y":1}]`, `,"points":[]`, `,"points":[],"times":[]`,
		`,"points":[{"x":0,"y":1}],"times":[0]`, `,"times":null`, `,"times":[null]`,
		`,"times":["0"]`, `,"times":[1e500]`, `,"times":[-0.01]`, `,"times":[0,0.401]`,
		`,"times":[` + strings.Repeat("0,", 20) + `0]`,
	} {
		video("invalid", extra, 400)
	}
	post("invalid", photo.MessageID, photo.Artifact.ID, `,"times":[0]`, 400)
	post("invalid", photo.MessageID, photo.Artifact.ID, `,"times":[]`, 400)
	post("invalid", source.MessageID, unknown.Artifact.ID, `,"times":[0]`, 404)
	post("invalid", unknown.MessageID, unknown.Artifact.ID, `,"times":[-1]`, 400)
	for _, seconds := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "test", ReplyTo: &chatdata.ReplyInput{MessageID: unknown.MessageID,
			ReplyImage: &chatdata.ReplyImage{ArtifactID: unknown.Artifact.ID, Times: []float64{seconds}}}})
		if !errors.Is(err, record.ErrInvalid) {
			t.Fatalf("accepted %g: %v", seconds, err)
		}
	}
	_, err = s.Submit(ctx, workdata.Submission{SessionID: fork.ID, Text: "test", ReplyTo: &chatdata.ReplyInput{MessageID: source.MessageID,
		ReplyImage: &chatdata.ReplyImage{ArtifactID: source.Artifact.ID}}})
	if !errors.Is(err, chatdata.ErrReplySourceNotFound) {
		t.Fatalf("inherited clip: %v", err)
	}
	const times = `,"times":[0.4,0]`
	var accepted workdata.Work
	sqltest.Require(t, json.Unmarshal(video("marked", times, 202), &accepted))
	want := &chatdata.ReplyImage{ArtifactID: source.Artifact.ID, Times: []float64{0.4, 0}}
	if !reflect.DeepEqual(accepted.ReplyTo.ReplyImage, want) {
		t.Fatalf("accepted: %+v", accepted.ReplyTo.ReplyImage)
	}
	video("marked", times, 202)
	video("marked", `,"times":[0,0.4]`, 409)
	video("marked", `,"times":[0.3,0]`, 409)
	video("marked", "", 409)
	video("plain", "", 202)
	video("plain", `,"times":[]`, 202)
	post("unknown", unknown.MessageID, unknown.Artifact.ID, `,"times":[`+strings.Repeat("0,", 19)+`123.4]`, 202)

	history, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(history) != 6 {
		t.Fatalf("unexpected posts: %+v", history)
	}
	reply := history[3]
	if len(reply.Attachments) != 0 || reply.ReplyTo == nil || reply.ReplyTo.MessageID != source.MessageID ||
		reply.ReplyTo.Summary != "原视频" || !reflect.DeepEqual(reply.ReplyTo.ReplyImage, want) {
		t.Fatalf("wrong reference: %+v", reply)
	}
	sqltest.ReadMessageReplySSE(t, ctx, api, session.ID, reply)
	for _, query := range []string{"", "?around=" + reply.ID + "&limit=1"} {
		raw := sqltest.PCRequest(t, api, "GET", path+query, "", 200)
		if !bytes.Contains(raw, []byte(`"times":[0.4,0]`)) || bytes.Contains(raw, []byte(`"points"`)) {
			t.Fatalf("incorrect annotations: %s", raw)
		}
	}
	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, source.Artifact.ID))
	video("deleted", times, 404)
	video("marked", times, 202)
	ref, _, err := s.MessageReplyContext(ctx, accepted)
	sqltest.Require(t, err)
	if ref.ReplyImage != nil {
		t.Fatal("deleted video still available for inference")
	}
}

func TestVideoReplyModelInput(t *testing.T) {
	for _, generated := range []bool{false, true} {
		t.Run(fmt.Sprintf("generated=%v", generated), func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "视频讨论"})
			sqltest.Require(t, err)
			clip, err := os.ReadFile("../../../shared/media/testdata/clip.mp4")
			sqltest.Require(t, err)
			if generated {
				_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "做个视频"})
				sqltest.Require(t, err)
				work, err := s.Claim(ctx, "fixture", time.Minute)
				sqltest.Require(t, err)
				_, err = s.WriteArtifact(ctx, work, artifactsdata.ArtifactWrite{
					PresentNow: true, Key: "video", Signature: common.SHA256Hex([]byte("fixture")), Path: "art/日落.mp4", MediaType: artifactsdata.VideoMediaType, Content: clip})
				sqltest.Require(t, err)
				sqltest.Require(t, s.FinishWithQuickReplies(ctx, work, "好了", []chatdata.QuickReplyOption{{ID: "continue", Text: "继续"}, {ID: "stop", Text: "完成"}}))
			} else {
				_, _, err = s.ImportVideo(ctx, session.ID, artifactsdata.VideoImport{RequestID: "video", Name: "日落.mp4", Content: clip, Thumbnail: replyPNG(t), AttachToChat: true})
				sqltest.Require(t, err)
			}
			all, err := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			source := all[len(all)-1]
			if generated {
				if source.QuickReplies == nil || len(source.Attachments) != 0 {
					t.Fatal("video displaced quick replies")
				}
				source = all[len(all)-2]
			}
			clipRef := source.Attachments[0]
			sqltest.ReadMessageReplySSE(t, ctx, server.New(s, server.Config{}), session.ID, source)
			send := captureReplyInputs(t, s, session.ID, true)
			body := fmt.Sprintf(`{"text":"1. 0:00 • 这一帧有啥\n2. 开头呢","replyTo":{"messageId":%q,"artifactId":%q,"times":[0.3,0]}}`, source.ID, clipRef.ID)
			for turn, request := range []string{body, `{"text":"继续"}`} {
				text, images := send(request)
				for _, want := range []string{"1. 0:00 • 这一帧有啥", source.ID, clipRef.ID, "日落.mp4", "时长 0.400 秒", "没有声音", "artifact:" + clipRef.ID, "第 1 条评论对应 0.3 秒", "第 2 条评论对应 0 秒"} {
					if !strings.Contains(text, want) {
						t.Fatalf("missing %q: %s", want, text)
					}
				}
				if turn == 0 && video.Available {
					if len(images) != 2 || !strings.Contains(text, "第 1 张 0 秒（第 2 条评论）") || !strings.Contains(text, "第 2 张 0.3 秒（第 1 条评论）") {
						t.Fatalf("missing or misordered frames: %d %s", len(images), text)
					}
				} else if len(images) != 0 {
					t.Fatalf("unexpected video replay: %d %s", len(images), text)
				}
			}
		})
	}
}

func TestUploadedVideoModelInput(t *testing.T) {
	for _, vision := range []bool{true, false} {
		t.Run(fmt.Sprintf("vision=%v", vision), func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "发送视频"})
			sqltest.Require(t, err)
			clip, err := os.ReadFile("../../../shared/media/testdata/clip.mp4")
			sqltest.Require(t, err)
			draft, _, err := s.StageUpload(ctx, artifactsdata.UploadInput{RequestID: "video", Name: "一段.mp4", Content: clip})
			sqltest.Require(t, err)
			send := captureReplyInputs(t, s, session.ID, vision)
			for n, body := range []string{fmt.Sprintf(`{"attachments":[%q]}`, draft.ID), `{"text":"继续"}`} {
				text, images := send(body)
				want := 0
				if n == 0 && vision && video.Available {
					want = 1
				}
				if len(images) != want || !strings.Contains(text, "artifact:"+strings.TrimPrefix(draft.ID, "upl_")) || !strings.Contains(text, "时长 0.400 秒") {
					t.Fatal(n, text, len(images))
				}
			}
		})
	}
}
