package pdf

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"context"
	"errors"

	"io"
	"strings"
	"testing"
)

type printerFunc func(context.Context, string, io.Writer) error

func (f printerFunc) PrintPDF(ctx context.Context, html string, output io.Writer) error {
	return f(ctx, html, output)
}

func TestExportRendersTextWithoutActiveHTML(t *testing.T) {
	tests := []struct {
		mediaType string
		source    string
		wanted    string
	}{
		{"text/markdown", "# 阅读计划\n\n<script>unsafe</script>", "<h1>阅读计划</h1>"},
		{"text/plain", "<script>unsafe</script>\n原样文字", "&lt;script&gt;unsafe&lt;/script&gt;\n原样文字"},
	}
	for _, test := range tests {
		t.Run(test.mediaType, func(t *testing.T) {
			exporter := New(printerFunc(func(_ context.Context, html string, output io.Writer) error {
				if strings.Contains(html, "<script>") || !strings.Contains(html, test.wanted) ||
					!strings.Contains(html, "default-src 'none'") {
					t.Fatalf("unexpected HTML document: %s", html)
				}
				_, err := io.WriteString(output, "%PDF-\n%%EOF")
				return err
			}))
			if _, err := exporter.Export(t.Context(), test.mediaType, []byte(test.source)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExportRejectsInvalidAndExcessWork(t *testing.T) {
	started := make(chan struct{}, 2)
	exporter := New(printerFunc(func(ctx context.Context, _ string, _ io.Writer) error {
		started <- struct{}{}
		<-ctx.Done()
		return errors.New("Chromium pipe closed")
	}))
	if _, err := exporter.Export(t.Context(), "text/plain", []byte{0xff}); !errors.Is(err, ErrInvalidText) {
		t.Fatalf("invalid UTF-8 = %v", err)
	}
	if err := CheckSource("text/plain", artifactsdata.MaxWorkspaceTextBytes+1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("byte limit = %v", err)
	}
	if err := CheckSource("text/markdown", artifactsdata.MaxWorkspaceTextBytes); err != nil {
		t.Fatalf("document at byte limit = %v", err)
	}
	if err := CheckSource("video/mp4", 10); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported media type = %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := exporter.Export(ctx, "text/plain", []byte("test"))
			finished <- err
		}()
	}
	for range 2 {
		select {
		case <-started:
		case err := <-finished:
			t.Fatalf("render ended before admission: %v", err)
		}
	}
	if _, err := exporter.Export(t.Context(), "text/plain", []byte("test")); !errors.Is(err, ErrBusy) {
		t.Errorf("excess job = %v", err)
	}
	cancel()
	for range 2 {
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled job = %v", err)
		}
	}
}

func TestExportRequiresCompleteOutputWithinLimit(t *testing.T) {
	for _, test := range []struct {
		name  string
		write []byte
		want  error
	}{
		{"empty", nil, ErrUnavailable},
		{"truncated", []byte("%PDF-1.7"), ErrUnavailable},
		{"oversized", make([]byte, maxOutputBytes+1), ErrTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			exporter := New(printerFunc(func(_ context.Context, _ string, output io.Writer) error {
				_, err := output.Write(test.write)
				return err
			}))
			if pdf, err := exporter.Export(t.Context(), "text/plain", nil); pdf != nil || !errors.Is(err, test.want) {
				t.Fatalf("export returned %d bytes and %v, want %v", len(pdf), err, test.want)
			}
		})
	}
}

func TestExportPreservesPrinterDeadline(t *testing.T) {
	exporter := New(printerFunc(func(context.Context, string, io.Writer) error {
		return context.DeadlineExceeded
	}))
	if _, err := exporter.Export(t.Context(), "text/plain", nil); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("printer deadline = %v", err)
	}
}
