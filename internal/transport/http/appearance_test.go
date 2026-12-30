package http

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	voicecatalog "github.com/dearsprout/sprout/internal/features/voice/catalog"

	"github.com/dearsprout/sprout/internal/features/identity"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfiguredVoiceCatalogAndSelection(t *testing.T) {
	home := t.TempDir()
	service := voicecatalog.NewVoices(home)
	handler := newTestServer(&stubStore{}, Config{Voices: service})
	call := func(method, path, body string, status int, into any) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		if into != nil {
			if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.String()
	}
	const catalogPath, currentPath = "/api/v1/voice/catalog", "/api/v1/voice/current"
	var catalog voicecatalog.VoiceCatalog
	call(http.MethodGet, catalogPath, "", 200, &catalog)
	if catalog.Status != "unknown" || catalog.Reason != "not_configured" || catalog.Current.Source != "none" || catalog.Voices == nil {
		t.Fatalf("missing catalog: %+v", catalog)
	}
	call(http.MethodPut, currentPath, `{"voiceId":"quiet"}`, 503, nil)
	call(http.MethodPut, currentPath, `{}`, 400, nil)
	path := filepath.Join(home, "voices", "catalog.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	writeCatalog := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeCatalog(`{"voices":[]}`)
	call(http.MethodGet, catalogPath, "", 200, &catalog)
	if catalog.Status != "empty" || catalog.Current.Status != "empty" || len(catalog.Voices) != 0 {
		t.Fatalf("configured empty catalog: %+v", catalog)
	}
	call(http.MethodPut, currentPath, `{"voiceId":"quiet"}`, 404, nil)
	writeCatalog(`{"provider":"openai-realtime","defaultVoiceId":"bright","voices":[{"id":"quiet","name":"Quiet","providerVoiceId":"echo"},{"id":"bright","name":"Bright","providerVoiceId":"coral"}]}`)
	encoded := call(http.MethodGet, catalogPath, "", 200, &catalog)
	if catalog.Status != "available" || len(catalog.Voices) != 2 || catalog.Current.VoiceID != "bright" || catalog.Current.Source != "default" ||
		strings.Contains(encoded, "providerVoiceId") || strings.Contains(encoded, "coral") || service.ActiveVoiceID() != "coral" {
		t.Fatalf("populated catalog: %s", encoded)
	}
	var selection voicecatalog.VoiceSelection
	call(http.MethodPut, currentPath, `{"voiceId":"quiet"}`, 200, &selection)
	if selection.VoiceID != "quiet" || selection.Status != "available" || selection.Source != "stored" || selection.Revision != 1 {
		t.Fatalf("selected voice: %+v", selection)
	}
	call(http.MethodPut, currentPath, `{"voiceId":"quiet"}`, 200, &selection)
	if selection.Revision != 1 {
		t.Fatalf("redundant selection changed revision: %+v", selection)
	}
	if durable := voicecatalog.NewVoices(home); durable.ActiveVoiceID() != "echo" || durable.Current() != selection {
		t.Fatalf("selection was not persisted: %+v", durable.Current())
	}
	writeCatalog(`{"voices":[{"id":"bright","name":"Bright"}]}`)
	call(http.MethodGet, currentPath, "", 200, &selection)
	if selection.VoiceID != "quiet" || selection.Status != "unavailable" || service.ActiveVoiceID() != "" {
		t.Fatalf("missing selected voice: %+v", selection)
	}
	writeCatalog(`{"voices":[{"id":"repeated","name":"One"},{"id":"repeated","name":"Two"}]}`)
	call(http.MethodGet, catalogPath, "", 200, &catalog)
	if catalog.Status != "unknown" || catalog.Reason != "catalog_unreadable" {
		t.Fatalf("invalid catalog: %+v", catalog)
	}
	call(http.MethodPut, currentPath, `{"voiceId":null}`, 200, &selection)
	if selection.Source != "none" || selection.Revision != 2 || selection.Status != "unknown" {
		t.Fatalf("reset voice: %+v", selection)
	}
}

type appearanceTestStore struct {
	Store
	mu          sync.Mutex
	avatar      identitydata.AvatarState
	readErr     error
	afterUpdate func()
}

func (s *appearanceTestStore) Avatar(context.Context) (identitydata.AvatarState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.avatar, s.readErr
}

func (s *appearanceTestStore) UpdateAvatar(_ context.Context, update identitydata.AvatarUpdate) (identitydata.AvatarState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if update.WorkingImagePath != nil {
		s.avatar.WorkingImagePath = optionalTestImage(update.WorkingImagePath)
	}
	if update.WorkingDarkmodeImagePath != nil {
		s.avatar.WorkingDarkmodeImagePath = optionalTestImage(update.WorkingDarkmodeImagePath)
	}
	s.avatar.Revision++
	if s.afterUpdate != nil {
		s.afterUpdate()
	}
	return s.avatar, nil
}

func optionalTestImage(path *string) *string {
	if *path == "" {
		return nil
	}
	return path
}

func TestWorkingAvatarUploadRemovalAndIdentityEvents(t *testing.T) {
	home := t.TempDir()
	assets := identity.NewAssets(home)
	base := testAvatarPNG(t, color.RGBA{G: 255, A: 255})
	light := testAvatarPNG(t, color.RGBA{R: 255, A: 255})
	dark := testAvatarPNG(t, color.RGBA{B: 255, A: 255})
	basePath, _, err := assets.SaveImage(bytes.NewReader(base))
	if err != nil {
		t.Fatal(err)
	}
	store := &appearanceTestStore{avatar: identitydata.AvatarState{ImagePath: basePath, Revision: 7}}
	handler := newTestServer(store, Config{Identity: identity.NewDocuments(home), AvatarAssets: assets})
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/assistant/identity/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	events, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	scanner := bufio.NewScanner(events.Body)
	next := func() identityView {
		t.Helper()
		for scanner.Scan() {
			if body, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				return decodeAppearance(t, []byte(body))
			}
		}
		t.Fatalf("identity event did not arrive: %v", scanner.Err())
		return identityView{}
	}
	first := next()
	if first.Avatar.Variants != nil || first.Avatar.Image == "" || first.Avatar.Revision != 7 {
		t.Fatalf("initial identity: %+v", first)
	}
	put := func(images map[string][]byte, fields map[string]string, want int) identityView {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, testWorkingAvatarRequest(t, images, fields))
		if w.Code != want {
			t.Fatalf("working upload: %d, want %d: %s", w.Code, want, w.Body)
		}
		if want != http.StatusOK {
			return identityView{}
		}
		return decodeAppearance(t, w.Body.Bytes())
	}
	get := func(path string, want int, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || body != nil && !bytes.Equal(w.Body.Bytes(), body) {
			t.Fatalf("GET %s: got %d, want %d", path, w.Code, want)
		}
		return w
	}
	updated := put(map[string][]byte{"image": light, "darkmodeImage": dark}, nil, 200)
	if updated.Avatar.Variants == nil || updated.Avatar.Revision != 8 || updated.Avatar.Variants.Working.Revision != updated.Avatar.Revision {
		t.Fatalf("updated working identity: %+v", updated)
	}
	work := updated.Avatar.Variants.Working
	lightResponse := get(work.Image, 200, light)
	if etag := lightResponse.Header().Get("ETag"); etag != "" {
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+work.Image, nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Fatalf("conditional working image returned %d: %d bytes", w.Code, w.Body.Len())
		}
	} else {
		t.Fatal("working image has no validator")
	}
	rangeRequest := httptest.NewRequest(http.MethodGet, "http://localhost"+work.Image, nil)
	rangeRequest.Header.Set("Range", "bytes=0-3")
	partial := httptest.NewRecorder()
	handler.ServeHTTP(partial, rangeRequest)
	if partial.Code != http.StatusPartialContent || !bytes.Equal(partial.Body.Bytes(), light[:4]) {
		t.Fatalf("working image range returned %d: %d bytes", partial.Code, partial.Body.Len())
	}
	get(work.DarkmodeImage, 200, dark)
	get(updated.Avatar.Image, 200, base)
	head := httptest.NewRecorder()
	handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "http://localhost"+work.Image, nil))
	if head.Code != http.StatusOK || head.Header().Get("ETag") != lightResponse.Header().Get("ETag") || head.Body.Len() != 0 {
		t.Fatalf("working metadata response: %d %v (%d bytes)", head.Code, head.Header(), head.Body.Len())
	}
	put(map[string][]byte{"image": []byte("invalid image")}, nil, 400)
	put(nil, map[string]string{"chatThemeColorOverride": "#ffffff"}, 400)
	if event := next(); event.Avatar.Variants == nil || event.Avatar.Variants.Working != work || event.Avatar.Revision != work.Revision {
		t.Fatalf("working avatar change was not published: %+v", event)
	}
	clearedDark := put(nil, map[string]string{"removeDarkmodeImage": "true"}, 200)
	if clearedDark.Avatar.Variants == nil || clearedDark.Avatar.Variants.Working.DarkmodeImage != "" ||
		clearedDark.Avatar.Revision != 9 || clearedDark.Avatar.Variants.Working.Revision != 9 {
		t.Fatalf("dark removal: %+v", clearedDark)
	}
	get(work.DarkmodeImage, 404, nil)
	get(clearedDark.Avatar.Variants.Working.Image, 200, light)
	clearedAll := put(nil, map[string]string{"removeImage": "true"}, 200)
	if clearedAll.Avatar.Variants != nil || clearedAll.Avatar.Image == "" || clearedAll.Avatar.Revision != 10 {
		t.Fatalf("working removal changed ordinary avatar: %+v", clearedAll)
	}
	get(clearedAll.Avatar.Image, 200, base)
	get(work.Image, 404, nil)
	for event := next(); event.Avatar.Variants != nil; event = next() {
	}
	if err := events.Body.Close(); err != nil {
		t.Fatal(err)
	}
	reconnect, err := server.Client().Do(request.Clone(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer reconnect.Body.Close()
	scanner = bufio.NewScanner(reconnect.Body)
	if frame := next(); frame.Avatar.Variants != nil || frame.Avatar.Image != clearedAll.Avatar.Image || frame.Avatar.Revision != clearedAll.Avatar.Revision {
		t.Fatalf("reconnect did not start with current identity: %+v", frame)
	}
}

func TestWorkingAvatarValidatesBothSlotsBeforeWriting(t *testing.T) {
	home := t.TempDir()
	documents := identity.NewDocuments(home)
	before, after := "Before", "After"
	if _, err := documents.Update(identity.Update{Name: &before}); err != nil {
		t.Fatal(err)
	}
	store := &appearanceTestStore{afterUpdate: func() {
		if _, err := documents.Update(identity.Update{Name: &after}); err != nil {
			t.Fatal(err)
		}
	}}
	handler := newTestServer(store, Config{Identity: documents, AvatarAssets: identity.NewAssets(home)})
	light := testAvatarPNG(t, color.RGBA{R: 255, A: 255})
	both := map[string][]byte{"image": light, "darkmodeImage": light}
	directory := filepath.Join(home, "assets", "avatar")
	put := func(images map[string][]byte, fields map[string]string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, testWorkingAvatarRequest(t, images, fields))
		if w.Code != want {
			t.Fatalf("working upload: %d, want %d: %s", w.Code, want, w.Body)
		}
		return w
	}
	put(both, map[string]string{"removeDarkmodeImage": "true"}, http.StatusBadRequest)
	put(map[string][]byte{"image": light, "darkmodeImage": []byte("invalid")}, nil, http.StatusBadRequest)
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an invalid dark slot created the asset directory: %v", err)
	}
	if got, _ := store.Avatar(t.Context()); got.Revision != 0 {
		t.Fatalf("invalid upload changed the avatar state: %+v", got)
	}
	view := decodeAppearance(t, put(both, nil, http.StatusOK).Body.Bytes())
	if view.Name != after || view.Avatar.Variants == nil || view.Avatar.Variants.Working.Revision != 1 {
		t.Fatalf("upload response did not use the latest profile and committed avatar: %+v", view)
	}
	avatar, err := store.Avatar(t.Context())
	if err != nil || avatar.WorkingImagePath == nil || avatar.WorkingDarkmodeImagePath == nil ||
		*avatar.WorkingImagePath != *avatar.WorkingDarkmodeImagePath {
		t.Fatalf("identical slots did not share the same asset: %+v (%v)", avatar, err)
	}
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 1 {
		t.Fatalf("asset objects: %v (%v)", files, err)
	}
	path := filepath.Join(directory, files[0].Name())
	stamp := time.Unix(1000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	put(both, nil, http.StatusOK)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(stamp) {
		t.Fatalf("identical upload rewrote its stored asset: %s", info.ModTime())
	}
}

func TestWorkingAvatarReadFailureIsVisible(t *testing.T) {
	home := t.TempDir()
	store := &appearanceTestStore{readErr: errors.New("internal storage failure")}
	handler := newTestServer(store, Config{Identity: identity.NewDocuments(home), AvatarAssets: identity.NewAssets(home)})
	for _, path := range []string{"/api/v1/assistant/identity", "/api/v1/assistant/identity/events", "/api/v1/assistant/avatar/working/image"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "internal storage") || !strings.Contains(w.Body.String(), `"code":"internal_error"`) {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
}

func decodeAppearance(t *testing.T, body []byte) identityView {
	t.Helper()
	var view identityView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func testAvatarPNG(t *testing.T, rgb color.RGBA) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.SetRGBA(0, 0, rgb)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testWorkingAvatarRequest(t *testing.T, images map[string][]byte, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for slot, data := range images {
		part, err := form.CreateFormFile(slot, "frame.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range fields {
		if err := form.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, "http://localhost/api/v1/assistant/avatar/working", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	return r
}
