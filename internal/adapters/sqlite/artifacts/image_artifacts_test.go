package artifacts_test

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestImageArtifactImport(t *testing.T) {
	s, ctx := sqltest.Database(t)
	origin, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "Photo"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other"})
	sqltest.Require(t, err)
	var content bytes.Buffer
	sqltest.Require(t, png.Encode(&content, image.NewGray(image.Rect(0, 0, 800, 400))))
	input := artifactsdata.ImageImport{RequestID: "photo-request", Name: "Photo.png", Caption: "my photo", AttachToChat: true, Content: content.Bytes()}
	type outcome struct {
		result  artifactsdata.ImageImportResult
		created bool
		err     error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() { r, c, e := s.ImportImage(ctx, origin.ID, input); results <- outcome{r, c, e} }()
	}
	first, second := <-results, <-results
	sqltest.Require(t, first.err)
	sqltest.Require(t, second.err)
	if first.created == second.created || first.result != second.result || first.result.MessageID == "" {
		t.Fatalf("duplicate upload: %+v %+v", first, second)
	}
	item := first.result
	if !item.Artifact.HasThumbnail {
		t.Fatal("image thumbnail flag missing")
	}
	messages, err := s.Messages(ctx, origin.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || len(messages[0].Attachments) != 1 || messages[0].Attachments[0] != item.Artifact || messages[0].Text != "my photo" {
		t.Fatalf("message: %+v", messages)
	}
	var workCount int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE session_id=?1`, origin.ID).Scan(&workCount))
	if workCount != 0 {
		t.Fatal("upload started a model run")
	}
	_, data, err := s.ArtifactContent(ctx, origin.ID, item.Artifact.ID, false)
	sqltest.Require(t, err)
	if !bytes.Equal(data, content.Bytes()) {
		t.Fatal("original changed")
	}
	_, thumb, err := s.ArtifactContent(ctx, origin.ID, item.Artifact.ID, true)
	sqltest.Require(t, err)
	cfg, err := png.DecodeConfig(bytes.NewReader(thumb))
	sqltest.Require(t, err)
	if cfg.Width != 384 || cfg.Height != 192 {
		t.Fatalf("thumbnail %+v", cfg)
	}
	if _, _, err := s.ArtifactContent(ctx, other.ID, item.Artifact.ID, false); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross session: %v", err)
	}
	conflict := input
	conflict.Caption = "different"
	if _, _, err := s.ImportImage(ctx, origin.ID, conflict); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("changed replay: %v", err)
	}
	for _, name := range []string{string([]byte{0xff}) + ".png", "../photo.png", "photo.jpg", "photo.svg", "bad\\photo.png"} {
		bad := input
		bad.Name = name
		if _, _, err := s.ImportImage(ctx, origin.ID, bad); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("invalid name %q: %v", name, err)
		}
	}
	library := input
	library.AttachToChat = false
	imported, created, err := s.ImportImage(ctx, other.ID, library)
	sqltest.Require(t, err)
	if !created || imported.MessageID != "" || imported.Artifact.ID == item.Artifact.ID {
		t.Fatalf("library import %+v", imported)
	}
	sqltest.Require(t, s.DeleteArtifact(ctx, origin.ID, item.Artifact.ID))
	replay, created, err := s.ImportImage(ctx, origin.ID, input)
	sqltest.Require(t, err)
	if created || replay.Artifact.Status != artifactsdata.ArtifactDeleted || replay.MessageID != item.MessageID {
		t.Fatalf("deleted replay %+v", replay)
	}
	messages, err = s.Messages(ctx, origin.ID, 10)
	sqltest.Require(t, err)
	if messages[0].Attachments[0].Status != artifactsdata.ArtifactDeleted {
		t.Fatal("deleted image resurrected")
	}
	sqltest.Require(t, s.DeleteSession(ctx, origin.ID))
	if _, _, err := s.ImportImage(ctx, origin.ID, input); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived import: %v", err)
	}
}

func TestImageImportReinitializationPreservesExistingData(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Existing user history"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "keep my history"})
	sqltest.Require(t, err)
	video, _, err := s.ImportVideo(ctx, session.ID, artifactsdata.VideoImport{RequestID: "old-video", Name: "prior.mp4", Content: videoFixture(t), AttachToChat: true})
	sqltest.Require(t, err)
	retained := func() string {
		return string(sqltest.SnapshotRows(t, s, ctx, "SELECT * FROM sessions")) +
			string(sqltest.SnapshotRows(t, s, ctx, "SELECT * FROM messages")) +
			string(sqltest.SnapshotRows(t, s, ctx, "SELECT * FROM artifacts")) +
			string(sqltest.SnapshotRows(t, s, ctx, "SELECT * FROM video_imports"))
	}
	before := retained()
	sqltest.Require(t, s.Migrate(ctx))
	sqltest.Require(t, s.Migrate(ctx))
	if retained() != before {
		t.Fatal("upgrade changed existing records")
	}
	var versions int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&versions))
	if versions != common.SchemaVersion {
		t.Fatalf("versions %d", versions)
	}
	original, err := s.ArtifactStream(ctx, session.ID, video.Artifact.ID)
	sqltest.Require(t, err)
	if original.Artifact != video.Artifact {
		t.Fatal("old video no longer readable")
	}
	var content bytes.Buffer
	sqltest.Require(t, png.Encode(&content, image.NewGray(image.Rect(0, 0, 2, 2))))
	_, created, err := s.ImportImage(ctx, session.ID, artifactsdata.ImageImport{RequestID: "new-photo", Name: "photo.png", Content: content.Bytes()})
	sqltest.Require(t, err)
	if !created {
		t.Fatal("image import unavailable after upgrade")
	}
}
