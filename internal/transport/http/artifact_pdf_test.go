package http

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"
	browser "github.com/dearsprout/sprout/internal/features/browser/api/window"
)

type pdfArtifactStore struct{ Store }

var pdfFixture = artifactsdata.Artifact{ID: "file", Name: "file.md", MediaType: "text/markdown", Status: artifactsdata.ArtifactReady}

func (pdfArtifactStore) Artifact(context.Context, string, string) (artifactsdata.Artifact, error) {
	return pdfFixture, nil
}

func (pdfArtifactStore) ArtifactContent(context.Context, string, string, bool) (artifactsdata.Artifact, []byte, error) {
	return pdfFixture, []byte("# Example"), nil
}

type interruptedPrinter struct{ started chan struct{} }

func (p interruptedPrinter) PrintPDF(ctx context.Context, _ string, _ io.Writer) error {
	close(p.started)
	<-ctx.Done()
	return errors.New("Chromium pipe closed")
}

func TestArtifactPDFInterruptedHTTP(t *testing.T) {
	for _, test := range []struct {
		name    string
		timeout time.Duration
		status  int
	}{
		{"server shutdown", 0, http.StatusServiceUnavailable},
		{"deadline", time.Second, http.StatusGatewayTimeout},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, stop := context.WithCancel(t.Context())
			defer stop()
			started := make(chan struct{})
			handler := newTestServer(pdfArtifactStore{}, Config{
				ArtifactPDF: documentpdf.New(interruptedPrinter{started}),
			})
			app := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.timeout > 0 {
					ctx, cancel := context.WithTimeout(r.Context(), test.timeout)
					defer cancel()
					r = r.WithContext(ctx)
				}
				handler.ServeHTTP(w, r)
			}))
			app.Config.BaseContext = func(net.Listener) context.Context { return parent }
			app.Start()
			defer app.Close()
			go func() {
				select {
				case <-started:
					if test.timeout == 0 {
						stop()
					}
				case <-parent.Done():
				}
			}()

			client := app.Client()
			client.Timeout = 5 * time.Second
			res, err := client.Get(app.URL + "/api/v1/sessions/chat/artifacts/file/pdf")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != test.status || len(body) == 0 || res.Header.Get("Content-Type") != "application/json; charset=utf-8" {
				t.Fatalf("response = %d, %q (%s), want %d and JSON", res.StatusCode, body, res.Header.Get("Content-Type"), test.status)
			}
		})
	}
}

func TestBrowserFailuresStayOutOfHTTPAndLogs(t *testing.T) {
	var logs bytes.Buffer
	core := &httpCore{logger: slog.New(slog.NewTextHandler(&logs, nil))}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	err := fmt.Errorf("sudo /private/fixture: %w", browser.ErrUnavailable)
	w := httptest.NewRecorder()
	(&browserRoutes{httpCore: core}).browserError(w, r, err)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "browser window is no longer available") || strings.Contains(w.Body.String(), "fixture") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	core.failArtifactPDF(w, r, fmt.Errorf("%w: %w", documentpdf.ErrUnavailable, err))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "PDF export unavailable") || strings.Contains(w.Body.String()+logs.String(), "fixture") {
		t.Fatal(w.Code, w.Body.String(), logs.String())
	}
}
