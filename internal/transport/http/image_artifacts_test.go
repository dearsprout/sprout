package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"bytes"
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/shared/media"
	"mime/multipart"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestReadImageImport(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields [][2]string
		file   []byte
		status int
	}{
		{"valid", [][2]string{{"requestId", "photo-1"}, {"attachToChat", "true"}, {"caption", "photo"}}, []byte("validated in store"), 200},
		{"duplicate", [][2]string{{"requestId", "a"}, {"requestId", "b"}}, nil, 400},
		{"unknown", [][2]string{{"requestId", "a"}, {"thumbnail", "x"}}, nil, 400},
		{"boolean", [][2]string{{"requestId", "a"}, {"attachToChat", "yes"}}, nil, 400},
		{"missing request", nil, nil, 400},
		{"oversized", [][2]string{{"requestId", "a"}}, make([]byte, media.MaxImageBytes+1), 413},
	} {
		t.Run(test.name, func(t *testing.T) {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			for _, f := range test.fields {
				if err := form.WriteField(f[0], f[1]); err != nil {
					t.Fatal(err)
				}
			}
			if test.file != nil {
				part, err := form.CreateFormFile("file", "photo.png")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = part.Write(test.file); err != nil {
					t.Fatal(err)
				}
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/", &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			rec := httptest.NewRecorder()
			input, ok := readImageImport(rec, req)
			if rec.Code != test.status || ok != (test.status == 200) {
				t.Fatalf("status=%d ok=%t body=%s", rec.Code, ok, rec.Body)
			}
			if ok && (input.Name != "photo.png" || !input.AttachToChat || input.Caption != "photo" || !bytes.Equal(input.Content, test.file)) {
				t.Fatalf("input %+v", input)
			}
		})
	}
}

type imageImportStub struct {
	*stubStore
	result  artifactsdata.ImageImportResult
	created bool
	err     error
	session string
	input   artifactsdata.ImageImport
}

func (s *imageImportStub) ImportImage(_ context.Context, session string, input artifactsdata.ImageImport) (artifactsdata.ImageImportResult, bool, error) {
	s.session, s.input = session, input
	return s.result, s.created, s.err
}

func TestImageImportRoute(t *testing.T) {
	for _, tc := range []struct {
		created bool
		err     error
		status  int
	}{{true, nil, 201}, {false, nil, 200}, {false, recorderr.ErrConflict, 409}, {false, recorderr.ErrNotFound, 404}, {false, recorderr.ErrInvalid, 400}} {
		store := &imageImportStub{stubStore: &stubStore{}, created: tc.created, err: tc.err, result: artifactsdata.ImageImportResult{Artifact: artifactsdata.Artifact{ID: "photo-1"}, MessageID: "message-1"}}
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("requestId", "upload-1"); err != nil {
			t.Fatal(err)
		}
		part, err := form.CreateFormFile("file", "photo.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("image data")); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://localhost/api/v1/sessions/session-1/artifacts/images", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		rec := httptest.NewRecorder()
		app := newTestServer(store, Config{})
		app.ServeHTTP(rec, req)
		if rec.Code != tc.status || store.session != "session-1" || store.input.RequestID != "upload-1" {
			t.Fatalf("route %d %s", rec.Code, rec.Body)
		}
		if tc.err == nil {
			var result artifactsdata.ImageImportResult
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result != store.result {
				t.Fatalf("result %+v", result)
			}
		}
		capReq := httptest.NewRequest("GET", "http://localhost/api/v1/artifacts/capabilities", nil)
		capRec := httptest.NewRecorder()
		app.ServeHTTP(capRec, capReq)
		var caps struct {
			Image struct {
				Configured      bool
				ImportAvailable bool
				MaxBytes        int
				MediaTypes      []string
			}
		}
		if err := json.Unmarshal(capRec.Body.Bytes(), &caps); err != nil {
			t.Fatal(err)
		}
		if capRec.Code != 200 || caps.Image.Configured || !caps.Image.ImportAvailable || caps.Image.MaxBytes != media.MaxImageBytes || len(caps.Image.MediaTypes) != 2 {
			t.Fatalf("capabilities %s", capRec.Body)
		}
	}
}

type blockingImageStore struct {
	*stubStore
	entered chan struct{}
	release chan struct{}
}

func (s *blockingImageStore) ImportImage(ctx context.Context, _ string, _ artifactsdata.ImageImport) (artifactsdata.ImageImportResult, bool, error) {
	s.entered <- struct{}{}
	select {
	case <-s.release:
		return artifactsdata.ImageImportResult{}, true, nil
	case <-ctx.Done():
		return artifactsdata.ImageImportResult{}, false, ctx.Err()
	}
}
func TestImageImportAdmissionLimit(t *testing.T) {
	store := &blockingImageStore{stubStore: &stubStore{}, entered: make(chan struct{}, 2), release: make(chan struct{})}
	app := newTestServer(store, Config{})
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(store.release)
	request := func() *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("requestId", "photo-1")
		_ = form.Close()
		req := httptest.NewRequest("POST", "http://localhost/api/v1/sessions/session-1/artifacts/images", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); request() }()
		select {
		case <-store.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("upload not admitted")
		}
	}
	rec := request()
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("busy response %d %v", rec.Code, rec.Header())
	}
}
