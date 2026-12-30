package chromium

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumPrintPDFWithoutNetwork(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	var requests atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("<!doctype html><p>Test origin</p>"))
	}))
	defer fixture.Close()
	launcher := &Launcher{
		config:    Config{Executable: executable, ProfileDir: filepath.Join(t.TempDir(), "profiles")},
		testHosts: map[string]string{"pdf.test:80": fixture.Listener.Addr().String()},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	control, err := launcher.launch(ctx, newProxyScope())
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	if _, err := control.Navigate(ctx, "http://pdf.test/"); err != nil {
		t.Fatal(err)
	}
	control.Close()
	before := requests.Load()
	if before == 0 {
		t.Fatal("network fixture did not receive the control request")
	}
	const html = `<!doctype html><p>PDF export</p><img src="http://pdf.test/image">
<script>document.body.insertAdjacentHTML('beforeend', '<p style="break-before:page">Script page</p>')</script>`
	var pdfOutput bytes.Buffer
	if err := launcher.PrintPDF(ctx, html, &pdfOutput); err != nil {
		t.Fatal(err)
	}
	pdf := pdfOutput.Bytes()
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) || !bytes.HasSuffix(bytes.TrimSpace(pdf), []byte("%%EOF")) {
		t.Fatal("Chromium did not return a complete PDF")
	}
	if pages := len(regexp.MustCompile(`/Type /Page\b`).FindAll(pdf, -1)); pages != 1 {
		t.Fatalf("offline print contains %d pages, expected one without the scripted page", pages)
	}
	if got := requests.Load(); got != before {
		t.Fatalf("offline render reached the test origin %d times", got-before)
	}
	profiles, err := os.ReadDir(launcher.config.ProfileDir)
	if err != nil || len(profiles) != 0 {
		t.Fatalf("temporary Chromium profile was not cleaned up: %v, %v", profiles, err)
	}
}
