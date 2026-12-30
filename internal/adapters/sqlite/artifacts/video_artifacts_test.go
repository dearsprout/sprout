package artifacts_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"image"
	"image/png"
	"io"
	"os"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func videoFixture(t *testing.T) []byte {
	t.Helper()
	clip, err := os.ReadFile("../../../shared/media/testdata/clip.mp4")
	sqltest.Require(t, err)
	// An ISO BMFF free box lets the stream exercise multiple storage blocks
	// while the original movie and its chunk offsets stay intact.
	free := make([]byte, (256<<10)+100)
	binary.BigEndian.PutUint32(free, uint32(len(free)))
	copy(free[4:], "free")
	return append(clip, free...)
}

func TestVideoArtifactImport(t *testing.T) {
	s, ctx := sqltest.Database(t)
	origin, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "Video source"})
	sqltest.Require(t, err)
	foreign, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other"})
	sqltest.Require(t, err)
	var cover bytes.Buffer
	sqltest.Require(t, png.Encode(&cover, image.NewGray(image.Rect(0, 0, 9, 9))))
	content := videoFixture(t)
	input := artifactsdata.VideoImport{RequestID: "local-upload", Name: " Clip.mp4 ", Caption: " Clip from my camera ",
		AttachToChat: true, Content: content, Thumbnail: cover.Bytes()}
	type importCall struct {
		item    artifactsdata.VideoImportResult
		created bool
		err     error
	}
	results := make(chan importCall, 2)
	for range 2 {
		go func() {
			item, created, err := s.ImportVideo(ctx, origin.ID, input)
			results <- importCall{item, created, err}
		}()
	}
	first, second := <-results, <-results
	sqltest.Require(t, first.err)
	sqltest.Require(t, second.err)
	item := first.item
	if first.created == second.created || item != second.item || item.MessageID == "" ||
		item.Artifact.Name != "Clip.mp4" || item.Artifact.Status != artifactsdata.ArtifactReady ||
		item.Artifact.MediaType != artifactsdata.VideoMediaType || !item.Artifact.HasThumbnail || item.Artifact.Size != len(content) {
		t.Fatalf("imports = %+v, %+v", first, second)
	}

	conflict := input
	conflict.AttachToChat = false
	if _, _, err := s.ImportVideo(ctx, origin.ID, conflict); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("changed retry = %v", err)
	}
	invalid := input
	invalid.RequestID = "bad-cover"
	invalid.Thumbnail = []byte("invalid")
	if _, _, err := s.ImportVideo(ctx, origin.ID, invalid); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("invalid cover = %v", err)
	}

	items, err := s.Artifacts(ctx, origin.ID)
	sqltest.Require(t, err)
	if len(items) != 1 || items[0] != item.Artifact {
		t.Fatalf("library = %+v", items)
	}
	messages, err := s.Messages(ctx, origin.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].ID != item.MessageID || messages[0].Role != "user" ||
		messages[0].Text != "Clip from my camera" || len(messages[0].Attachments) != 1 ||
		messages[0].Attachments[0] != item.Artifact {
		t.Fatalf("chat = %+v", messages)
	}
	events, err := s.Events(ctx, origin.ID, 0, 20)
	sqltest.Require(t, err)
	if len(events) != 2 || events[0].Type != "artifact.updated" || events[1].Type != "message.created" ||
		sqltest.EventMessage(t, events[1]).ID != item.MessageID || events[1].WorkID != "" {
		t.Fatalf("events = %+v", events)
	}
	var attachment struct {
		Attachments []artifactsdata.Artifact `json:"attachments"`
	}
	sqltest.Require(t, json.Unmarshal(events[1].Data, &attachment))
	if len(attachment.Attachments) != 1 || attachment.Attachments[0] != item.Artifact {
		t.Fatalf("event attachments = %+v", attachment)
	}
	var workCount int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE session_id=?1`, origin.ID).Scan(&workCount))
	if workCount != 0 {
		t.Fatalf("upload queued %d model turns", workCount)
	}

	video, err := s.ArtifactStream(ctx, origin.ID, item.Artifact.ID)
	sqltest.Require(t, err)
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(content))
	if video.Artifact != item.Artifact || video.ETag != tag {
		t.Fatalf("video metadata = %+v", video)
	}
	_, file, err := s.OpenArtifactFile(ctx, origin.ID, item.Artifact.ID)
	sqltest.Require(t, err)
	defer file.Close()
	if _, err = file.Seek(17, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(file)
	sqltest.Require(t, err)
	if !bytes.Equal(raw, content[17:]) {
		t.Fatal("changed stream")
	}
	_, image, err := s.ArtifactContent(ctx, origin.ID, item.Artifact.ID, true)
	sqltest.Require(t, err)
	if !bytes.Equal(image, cover.Bytes()) {
		t.Fatal("stored PNG did not match input")
	}
	if _, err := s.ArtifactStream(ctx, foreign.ID, item.Artifact.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session metadata = %v", err)
	}
	if _, _, err := s.OpenArtifactFile(ctx, foreign.ID, item.Artifact.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session video body = %v", err)
	}

	sqltest.Require(t, s.DeleteArtifact(ctx, origin.ID, item.Artifact.ID))
	sqltest.Require(t, s.DeleteArtifact(ctx, origin.ID, item.Artifact.ID))
	deleted, err := s.ArtifactStream(ctx, origin.ID, item.Artifact.ID)
	sqltest.Require(t, err)
	if deleted.Status != artifactsdata.ArtifactDeleted || deleted.ETag != tag || deleted.HasThumbnail {
		t.Fatalf("video tombstone = %+v", deleted)
	}
	if _, f, err := s.OpenArtifactFile(ctx, origin.ID, item.Artifact.ID); err != nil || f != nil {
		t.Fatalf("deleted video body = %v", err)
	}
	thumbItem, image, err := s.ArtifactContent(ctx, origin.ID, item.Artifact.ID, true)
	sqltest.Require(t, err)
	if thumbItem.Status != artifactsdata.ArtifactDeleted || len(image) != 0 {
		t.Fatalf("deleted PNG = %+v, %d bytes", thumbItem, len(image))
	}
	messages, err = s.Messages(ctx, origin.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || len(messages[0].Attachments) != 1 || messages[0].Attachments[0] != deleted.Artifact {
		t.Fatalf("message tombstone = %+v", messages)
	}
	replay, created, err := s.ImportVideo(ctx, origin.ID, input)
	sqltest.Require(t, err)
	if created || replay.Artifact != deleted.Artifact || replay.MessageID != item.MessageID {
		t.Fatalf("idempotent retry after delete = %+v, %t", replay, created)
	}
	sqltest.Require(t, s.DeleteSession(ctx, origin.ID))
}

func TestVideoArtifactWorkOutput(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Video output"})
	sqltest.Require(t, err)
	input, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "Make a short video"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "video-work-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != input.ID {
		t.Fatalf("claimed wrong work %s", work.ID)
	}
	sqltest.Require(t, s.SaveVideoTask(ctx, work, "fixture", "Generated.mp4", "signature", "job-1"))
	p, sig, id, err := s.VideoTask(ctx, work, "fixture")
	if err != nil || p != "Generated.mp4" || sig != "signature" || id != "job-1" {
		t.Fatal("video receipt", err)
	}
	content := videoFixture(t)
	writing := artifactsdata.ArtifactWrite{PresentNow: true, Key: "video-" + work.ID, Signature: common.SHA256Hex([]byte("video-fixture")), Path: "Generated.mp4",
		MediaType: artifactsdata.VideoMediaType, Content: content, Exclusive: true}
	item, err := s.WriteArtifact(ctx, work, writing)
	sqltest.Require(t, err)
	prior, err := s.ArtifactWriteResult(ctx, work, writing.Key, writing.Signature)
	sqltest.Require(t, err)
	if prior != item || item.HasThumbnail != video.Available || item.DurationMS != 400 || item.Width != 16 || item.Height != 16 {
		t.Fatalf("registered video = %+v, %+v", prior, item)
	}
	writing.Exclusive = false
	writing.Key += "-second"
	if _, err := s.WriteArtifact(ctx, work, writing); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("video overwrite = %v", err)
	}
	_, cover, err := s.ArtifactContent(ctx, session.ID, item.ID, true)
	if video.Available && (err != nil || len(cover) == 0) {
		t.Fatalf("generated video cover = %v", err)
	}
	sqltest.Require(t, s.Finish(ctx, work, "Your video is ready.", ""))
	chat, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(chat) != 3 || chat[1].Role != "assistant" || len(chat[1].Attachments) != 1 || chat[1].Attachments[0] != item {
		t.Fatalf("generated video was not attached = %+v", chat)
	}

	libraryOnly, created, err := s.ImportVideo(ctx, session.ID, artifactsdata.VideoImport{RequestID: "library-only",
		Name: item.Name, Content: content})
	sqltest.Require(t, err)
	if !created || libraryOnly.MessageID != "" || libraryOnly.Artifact.ID == item.ID {
		t.Fatalf("library-only video = %+v", libraryOnly)
	}
	chat, err = s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(chat) != 3 {
		t.Fatalf("library-only import created a message = %+v", chat)
	}
}

func TestMissingVideoCoverRetry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "cover retry"})
	sqltest.Require(t, err)
	attempts := 0
	cover := avatarRaster(t, 42)
	s.Rules.VideoCover = func(context.Context, []byte) ([]byte, error) {
		attempts++
		if attempts <= 2 {
			return nil, context.DeadlineExceeded
		}
		return cover, nil
	}
	in := artifactsdata.VideoImport{RequestID: "missing", Name: "clip.mp4", Content: videoFixture(t), AttachToChat: true}
	original, created, err := s.ImportVideo(ctx, session.ID, in)
	sqltest.Require(t, err)
	if !created || original.Artifact.HasThumbnail || attempts != 1 {
		t.Fatal("failed cover prevented import")
	}
	for range 3 {
		sqltest.Require(t, s.BackfillVideoCovers(ctx))
	}
	if attempts != 3 {
		t.Fatalf("attempts %d", attempts)
	}
	got, body, err := s.ArtifactContent(ctx, session.ID, original.Artifact.ID, true)
	sqltest.Require(t, err)
	if !got.ModifiedAt.After(original.Artifact.ModifiedAt) || !got.HasThumbnail || !bytes.Equal(body, cover) {
		t.Fatal("missing new thumbnail metadata")
	}
	events, err := s.Events(ctx, session.ID, 0, 20)
	sqltest.Require(t, err)
	if len(events) != 3 || events[2].Type != "artifact.updated" || !bytes.Contains(events[1].Data, []byte(`"hasThumbnail":true`)) {
		t.Fatal("missing invalidation or stale replay", events)
	}
	messages, err := s.Messages(ctx, session.ID, 5)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Attachments[0] != got {
		t.Fatal("stale message attachment")
	}
	replay, created, err := s.ImportVideo(ctx, session.ID, in)
	sqltest.Require(t, err)
	if created || replay.Artifact != got {
		t.Fatal("idempotency depends on generated cover")
	}
}

func TestVideoPublishSurvivesDecodeFailure(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "video output"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "video"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "video", time.Minute)
	sqltest.Require(t, err)
	s.Rules.VideoCover = func(context.Context, []byte) ([]byte, error) { return nil, video.ErrUnavailable }
	item, err := s.WriteArtifact(ctx, work, artifactsdata.ArtifactWrite{PresentNow: true, Key: "video", Signature: common.SHA256Hex([]byte("clip")), Path: "movie.mp4", MediaType: artifactsdata.VideoMediaType, Content: videoFixture(t)})
	sqltest.Require(t, err)
	if item.Status != artifactsdata.ArtifactReady || item.HasThumbnail {
		t.Fatal(item)
	}
	sqltest.Require(t, s.Finish(ctx, work, "好了", ""))
	history, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(history) != 3 || history[1].Attachments[0] != item {
		t.Fatal("video missing from assistant reply")
	}
}
