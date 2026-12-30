package artifacts_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	decoder "github.com/dearsprout/sprout/internal/adapters/exec/video"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestUploadAdmissionIsAtomicAndReplayable(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{ID: "uploads-chat", Title: "Uploads"})
	sqltest.Require(t, err)
	app := func(model string) http.Handler {
		return server.New(store, server.Config{Models: []string{model}, ModelImageInput: func(id string) bool { return id == "vision-fixture" }})
	}
	handler := app("vision-fixture")
	request := func(method, path, body string, status int) string {
		t.Helper()
		return sqltest.SettingsRequest(t, handler, method, path, body, status)
	}
	type uploadCapability struct {
		Available           bool
		ModelReceivesImages bool
	}
	var capability uploadCapability
	sqltest.Require(t, json.Unmarshal([]byte(request("GET", "/api/v1/uploads/capabilities", "", 200)), &capability))
	if !capability.Available || !capability.ModelReceivesImages {
		t.Fatalf("upload capability: %+v", capability)
	}
	handler = app("text-fixture")
	sqltest.Require(t, json.Unmarshal([]byte(request("GET", "/api/v1/uploads/capabilities", "", 200)), &capability))
	if capability.ModelReceivesImages {
		t.Fatal("capability did not follow selected main model")
	}
	upload := func(requestID, name string, data []byte, status int) artifactsdata.Upload {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		sqltest.Require(t, form.WriteField("requestId", requestID))
		file, err := form.CreateFormFile("file", name)
		sqltest.Require(t, err)
		_, err = file.Write(data)
		sqltest.Require(t, err)
		sqltest.Require(t, form.Close())
		req := httptest.NewRequestWithContext(ctx, "POST", "http://localhost/api/v1/uploads", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("upload %s: got %d, want %d: %s", name, response.Code, status, response.Body.String())
		}
		var saved artifactsdata.Upload
		if status < 300 {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &saved))
		}
		return saved
	}

	var photo bytes.Buffer
	sqltest.Require(t, png.Encode(&photo, image.NewGray(image.Rect(0, 0, 5, 4))))
	first := upload("png", "photo.bin", photo.Bytes(), 201)
	if duplicate := upload("png", "photo.bin", photo.Bytes(), 200); duplicate != first {
		t.Fatalf("retry changed receipt: %+v / %+v", first, duplicate)
	}
	upload("png", "other.png", photo.Bytes(), 409)
	upload("pdf", "unsupported.pdf", []byte("%PDF-1.7"), 415)
	upload("large", "large.txt", bytes.Repeat([]byte{'x'}, artifactsdata.MaxWorkspaceTextBytes+1), 413)
	upload("missing-image", "corrupt.png", photo.Bytes()[:12], 400)
	file := upload("text", "notes.md", []byte("# hello\n"), 201)
	video := upload("video", "video.dat", videoFixture(t), 201)
	removed := upload("remove", "remove.png", photo.Bytes(), 201)
	if first.Width != 5 || first.Height != 4 || !first.HasThumbnail || file.MediaType != "text/markdown" || video.MediaType != "video/mp4" ||
		video.HasThumbnail != decoder.Available || video.Width != 16 || video.Height != 16 || video.DurationMS != 400 {
		t.Fatalf("unexpected detected types or dimensions: %+v %+v %+v", first, file, video)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/uploads/"+first.ID+"/thumbnail", nil))
	if response.Code != 200 || response.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("thumbnail missing: %d", response.Code)
	}
	_, err = png.DecodeConfig(response.Body)
	sqltest.Require(t, err)
	events, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if len(events) != 0 {
		t.Fatalf("staging published chat events: %+v", events)
	}
	artifacts, err := store.Artifacts(ctx, session.ID)
	sqltest.Require(t, err)
	if len(artifacts) != 0 {
		t.Fatal("staging leaked into the resource library")
	}
	request("DELETE", "/api/v1/uploads/"+removed.ID, "", 204)
	request("DELETE", "/api/v1/uploads/"+removed.ID, "", 204)
	send := func(path, workID, text string, ids []string, want int) string {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"id": workID, "text": text, "attachments": ids})
		sqltest.Require(t, err)
		return request("POST", path, string(raw), want)
	}
	path := "/api/v1/sessions/" + session.ID + "/messages"
	missing := send(path, "same-work", "What is this?", []string{first.ID, removed.ID}, 404)
	var responseError struct {
		Code      string
		UploadIDs []string
	}
	sqltest.Require(t, json.Unmarshal([]byte(missing), &responseError))
	if responseError.Code != "upload_not_found" || !slices.Equal(responseError.UploadIDs, []string{removed.ID}) {
		t.Fatal(missing)
	}
	messages, err := store.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	events, err = store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if len(messages) != 0 || len(events) != 0 {
		t.Fatal("a failed send created a message or event")
	}
	ordered := []string{video.ID, first.ID, file.ID}
	firstWork := send(path, "same-work", "What is this?", ordered, 202)
	if replay := send(path, "same-work", "What is this?", ordered, 202); replay != firstWork {
		t.Fatalf("retry did not return the original work: %s", replay)
	}
	send(path, "same-work", "What is this?", []string{first.ID, video.ID, file.ID}, 409)
	send(path, "different-work", "", []string{first.ID}, 409)
	request("DELETE", "/api/v1/uploads/"+first.ID, "", 409)
	request("GET", "/api/v1/uploads/"+first.ID+"/thumbnail", "", 404)
	messages, err = store.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != "What is this?" || len(messages[0].Attachments) != 3 {
		t.Fatalf("unexpected visible messages: %+v", messages)
	}
	if got := messages[0].Attachments; got[0].Name != "video.dat" || got[1].Name != "photo.bin" || got[2].Name != "notes.md" {
		t.Fatalf("unexpected artifact order: %+v", got)
	}
	got := messages[0].Attachments
	if got[0].DurationMS != video.DurationMS || got[0].Width != video.Width || got[0].Height != video.Height {
		t.Fatalf("lost promoted video metadata: %+v", got[0])
	}
	for _, other := range got[1:] {
		if other.Width != 0 || other.Height != 0 || other.DurationMS != 0 {
			t.Fatalf("non-video gained display metadata: %+v", other)
		}
	}
	var accepted workdata.Work
	sqltest.Require(t, json.Unmarshal([]byte(firstWork), &accepted))
	currentArtifacts, err := store.WorkMessageAttachments(ctx, accepted)
	sqltest.Require(t, err)
	if !slices.Equal(currentArtifacts, messages[0].Attachments) {
		t.Fatalf("work attachment metadata: %+v", currentArtifacts)
	}
	events, err = store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	userEvents := 0
	for _, event := range events {
		if event.Type == "message.created" {
			userEvents++
			var data struct{ Attachments []artifactsdata.Artifact }
			sqltest.Require(t, json.Unmarshal(event.Data, &data))
			if !slices.Equal(data.Attachments, currentArtifacts) {
				t.Fatalf("SSE attachments disagree with history: %+v", data.Attachments)
			}
		}
	}
	if userEvents != 1 {
		t.Fatalf("expected a single message event, got %d", userEvents)
	}
	_, body, err := store.ArtifactContent(ctx, session.ID, currentArtifacts[2].ID, false)
	sqltest.Require(t, err)
	if string(body) != "# hello\n" {
		t.Fatalf("promoted file content: %q", body)
	}

	expiring := upload("expiry", "unused.txt", []byte("unused"), 201)
	sqltest.Require(t, store.PruneUploads(ctx, expiring.ExpiresAt.Add(time.Second)))
	send(path, "expired-work", "", []string{expiring.ID}, 404)
	another := upload("side", "side.png", photo.Bytes(), 201)
	raw, err := json.Marshal(map[string]any{"requestId": "side-first", "attachments": []string{another.ID}})
	sqltest.Require(t, err)
	request("POST", "/api/v1/sessions/upload-side/first-message", string(raw), 202)
	request("POST", "/api/v1/sessions/upload-side/first-message", string(raw), 202)
	messages, err = store.Messages(ctx, "upload-side", 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != "" || len(messages[0].Attachments) != 1 {
		t.Fatalf("attachment-only side chat failed: %+v", messages)
	}
	artifacts, err = store.Artifacts(ctx, session.ID)
	sqltest.Require(t, err)
	if len(artifacts) != 3 {
		t.Fatalf("duplicate, deleted or expired artifact in the library: %+v", artifacts)
	}
}

func TestUploadCanBeConsumedByOnlyOneConcurrentMessage(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "Concurrent upload"})
	sqltest.Require(t, err)
	upload, _, err := store.StageUpload(ctx, artifactsdata.UploadInput{RequestID: "shared-upload", Name: "notes.txt", Content: []byte("notes")})
	sqltest.Require(t, err)
	results := make(chan error, 2)
	for _, id := range []string{"first-request", "second-request"} {
		go func() {
			_, err := store.Submit(ctx, workdata.Submission{ID: id, SessionID: session.ID, Attachments: []string{upload.ID}})
			results <- err
		}()
	}
	successes, conflicts := 0, 0
	for range 2 {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, recorderr.ErrConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	messages, err := store.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if successes != 1 || conflicts != 1 || len(messages) != 1 || len(messages[0].Attachments) != 1 {
		t.Fatalf("same draft handled twice: %d successes, %d conflicts, messages %+v", successes, conflicts, messages)
	}
}
