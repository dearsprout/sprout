package settings

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	localhttps "github.com/dearsprout/sprout/internal/bootstrap/https"
	reset "github.com/dearsprout/sprout/internal/features/reset/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type pendingReset struct{ pending atomic.Bool }

func (s *pendingReset) Snapshot() (reset.State, <-chan struct{}) {
	return reset.State{Pending: s.pending.Load()}, nil
}
func (s *pendingReset) Reset(context.Context) (reset.Cursor, error) { return reset.Cursor{}, nil }

func TestHTTPSSamePort(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	address := l.Addr().String()
	plain, secure := "http://"+address, "https://"+address
	live, _, path := testModelSettings(t, "version: 1\nsettings: {}\n")
	h, err := localhttps.Open(filepath.Dir(path), address, false)
	if err != nil {
		t.Fatal(err)
	}
	h.Attach(live.SaveHTTPS)
	var resets pendingReset
	mux := http.NewServeMux()
	mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		w.Write(b)
	})
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		kind, b, err := c.Read(ctx)
		if err == nil {
			err = c.Write(ctx, kind, b)
		}
		if err != nil {
			t.Error(err)
		}
	})
	s := http.Server{Handler: server.Protect(address, nil, server.ResetHandler(&resets, mux, nil, h)), ReadHeaderTimeout: time.Second}
	listener := localhttps.SharePort(l, h.TLSConfig)
	listener.Timeout = 1500 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- s.Serve(listener) }()
	defer s.Close()
	client := &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	request := func(base, path, origin string, code int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != code || base == secure && (res.ProtoMajor != 2 || res.TLS == nil || res.TLS.NegotiatedProtocol != "h2") {
			t.Fatalf("%s: %d %s", path, res.StatusCode, res.Proto)
		}
		if path == setup.CertificatePath && code == 200 && (res.Header.Get("Content-Type") != "application/x-x509-ca-cert" || !strings.Contains(res.Header.Get("Content-Disposition"), "sprout-ca.cer")) {
			t.Fatal("missing certificate download headers")
		}
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const status = "/api/v1/server/https"
	dial := func() net.Conn {
		t.Helper()
		c, err := net.DialTimeout("tcp", address, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	reject := func() {
		t.Helper()
		c := dial()
		c.SetDeadline(time.Now().Add(time.Second))
		if _, err := c.Write([]byte{0x16, 3, 1}); err != nil {
			t.Fatal(err)
		}
		if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil || isTimeout(err) {
			t.Fatal("TLS not closed immediately", err)
		}
	}
	slow := dial()
	start := time.Now()
	if got := strings.TrimSpace(string(request(plain, status, plain, 200))); got != `{"enabled":false}` || time.Since(start) > time.Second {
		t.Fatal("slow connection blocked HTTP", got)
	}
	reject()
	request(plain, setup.CertificatePath, "", 404)
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			result, err := h.SetHTTPS(ctx, true)
			if err != nil || result.Fingerprint == "" || result.Fingerprint != h.HTTPSStatus().Fingerprint {
				t.Error("concurrent enable", err)
			}
		})
	}
	group.Wait()
	der := request(plain, setup.CertificatePath, "", 200)
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	client.CloseIdleConnections()
	client.Transport = &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer client.CloseIdleConnections()
	var view setup.HTTPSStatus
	if json.Unmarshal(request(plain, status, "", 200), &view) != nil || !view.Enabled || view.Fingerprint != localhttps.Fingerprint(der) || view.CertificateURL != setup.CertificatePath || view.URL != secure || view.ExpiresAt != ca.NotAfter.Format(time.RFC3339) {
		t.Fatal(view)
	}
	request(secure, status, secure, 200)
	request(secure, status, plain, 403)
	request(secure, status, "https://bad.invalid", 403)
	request(plain, status, secure, 403)
	if !bytes.Equal(der, request(secure, setup.CertificatePath, secure, 200)) {
		t.Fatal("DER differs")
	}
	slow.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err = slow.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatal("slow connection not dropped")
	}
	body := bytes.Repeat([]byte("upload-data"), 1<<15)
	for _, base := range []string{plain, secure} {
		res, err := client.Post(base+"/echo", "application/octet-stream", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || !bytes.Equal(body, b) {
			t.Fatal("payload corrupted", err)
		}
	}
	wsClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MaxVersion: tls.VersionTLS12}}}
	defer wsClient.CloseIdleConnections()
	var sockets []*websocket.Conn
	for _, base := range []string{plain, secure} {
		c, _, err := websocket.Dial(ctx, strings.Replace(base, "http", "ws", 1)+"/ws", &websocket.DialOptions{HTTPClient: wsClient, HTTPHeader: http.Header{"Origin": {base}}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		sockets = append(sockets, c)
	}
	resets.pending.Store(true)
	request(secure, "/ordinary", "", 503)
	request(plain, status, "", 200)
	request(secure, setup.CertificatePath, "", 200)
	stream, err := client.Get(secure + "/api/v1/server/reset/events")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if line, err := bufio.NewReader(stream.Body).ReadString('\n'); err != nil || line != ": reset subscription\n" {
		t.Fatal("SSE", line, err)
	}
	resets.pending.Store(false)
	if _, err := h.SetHTTPS(ctx, false); err != nil {
		t.Fatal(err)
	}
	reject()
	if string(request(secure, status, secure, 200)) != "{\"enabled\":false}\n" {
		t.Fatal("existing HTTP/2 connection lost")
	}
	if !bytes.Equal(der, request(plain, setup.CertificatePath, "", 200)) {
		t.Fatal("CA changed while disabled")
	}
	for _, c := range sockets {
		if err := c.Write(ctx, websocket.MessageText, []byte("still open")); err != nil {
			t.Fatal(err)
		}
		if _, b, err := c.Read(ctx); err != nil || string(b) != "still open" {
			t.Fatal(err)
		}
	}
	if info, err := h.SetHTTPS(ctx, true); err != nil || info.Fingerprint != view.Fingerprint {
		t.Fatal("CA changed after re-enable", err)
	}
	stream.Body.Close()
	client.CloseIdleConnections()
	request(secure, status, secure, 200)
	waiting := dial()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != http.ErrServerClosed {
		t.Fatal(err)
	}
	waiting.SetReadDeadline(time.Now().Add(time.Second))
	if _, err = waiting.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatal("leaked first-byte reader")
	}
}

func isTimeout(err error) bool { e, ok := err.(net.Error); return ok && e.Timeout() }
