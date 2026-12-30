package speech

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func fixtureFile(name string, body []byte, urls ...string) asset {
	return asset{name, int64(len(body)), fmt.Sprintf("%x", sha256.Sum256(body)), urls}
}

func TestLocalResumeMirrorAndHash(t *testing.T) {
	t.Parallel()
	const content = "verified content"
	for _, mode := range []string{"resume", "ignored", "hash", "range"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			l := NewLocal(t.TempDir(), nil)
			defer l.Close()
			if err := os.MkdirAll(l.dir, 0700); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path == "/first" {
					switch mode {
					case "hash":
						io.WriteString(w, strings.Repeat("!", len(content)))
					case "range":
						w.Header().Set("Content-Range", "bytes 0-15/16")
						w.WriteHeader(206)
					default:
						w.WriteHeader(503)
					}
					return
				}
				if mode == "hash" || mode == "range" {
					if r.Header.Get("Range") != "" {
						t.Error("corrupt partial retained")
					}
				} else if r.Header.Get("Range") != "bytes=6-" {
					t.Error("resume offset missing")
				}
				if mode == "resume" {
					w.Header().Set("Content-Range", "bytes 6-15/16")
					w.WriteHeader(206)
					io.WriteString(w, content[6:])
					return
				}
				io.WriteString(w, content)
			}))
			defer s.Close()
			l.client = s.Client()
			a := fixtureFile("model", []byte(content), s.URL+"/first", s.URL+"/second")
			l.files = []asset{a}
			p := filepath.Join(l.dir, a.name)
			if mode != "hash" {
				if err := os.WriteFile(p+".part", []byte(content[:6]), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := l.ensure(t.Context(), a); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(p); string(got) != content || calls.Load() != 2 || regularSize(p+".part") != 0 {
				t.Fatal("atomic recovery failed")
			}
		})
	}
}

func TestDownloadRedirects(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		ok       bool
	}{
		{"github.com", "https://release-assets.githubusercontent.com/file", true},
		{"modelscope.cn", "https://cdn-lfs-cn-1.modelscope.cn/file", true},
		{"huggingface.co", "https://cas-bridge.xethub.hf.co/file", true},
		{"github.com", "https://user@github.com/file", false},
		{"github.com", "https://githubusercontent.com.example.com/file", false},
		{"github.com", "http://github.com/file", false},
		{"github.com", "https://127.0.0.1/file", false},
		{"huggingface.co", "https://github.com/file", false},
	} {
		first, _ := http.NewRequest("GET", "https://"+tc.from, nil)
		first.Header.Set("Range", "bytes=12-")
		next, _ := http.NewRequest("GET", tc.to, nil)
		for _, k := range []string{"Authorization", "Cookie", "Referer", "X-User"} {
			next.Header.Set(k, "private")
		}
		err := downloadRedirect(next, []*http.Request{first})
		if (err == nil) != tc.ok || tc.ok && (len(next.Header) != 1 || next.Header.Get("Range") != "bytes=12-") {
			t.Errorf("unexpected redirect to %s", tc.to)
		}
	}
}

func TestLocalSelectionSpaceCancelRestart(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	l := NewLocal(home, nil)
	l.status.Supported = true
	defer l.Close()
	if _, err := os.Stat(l.dir); !os.IsNotExist(err) {
		t.Fatal("installed before selection")
	}
	l.free = func(string) (int64, error) { return 0, nil }
	l.Select(true)
	<-l.done
	if s := l.Status(); s.State != data.Failed || s.Reason != errSpace.Error() {
		t.Fatalf("%+v", s)
	}
	if status, fallback := l.Availability(); status.State == data.Ready || !fallback {
		t.Fatal("previous service removed too soon")
	}
	l.free = freeSpace
	started := make(chan struct{})
	canceled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(canceled)
	}))
	defer srv.Close()
	l.client = srv.Client()
	l.files[0].urls = []string{srv.URL}
	if err := l.Retry(); err != nil {
		t.Fatal(err)
	}
	<-started
	deadline := time.Now().Add(3 * time.Second)
	for l.Status().DownloadedBytes != 7 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	l.Select(false)
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("download not canceled")
	}
	next := NewLocal(home, nil)
	defer next.Close()
	next.status.Supported = true
	if next.downloaded() != 7 || next.Status().Selected {
		t.Fatal("lost partial download")
	}
	if next.Remove() != nil || next.Status().DiskBytes != 0 {
		t.Fatal("delete failed")
	}
}

type entry struct{ name, link, body string }

func makeArchive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: llamaVersion + "/" + e.name, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = e.link
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLocalArchiveConfined(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "archive.gz")
	server := entry{name: "llama-server", body: "binary"}
	for _, bad := range []entry{{name: "../escape"}, {name: "/outside"}, {name: "lib", link: "../escape"}, {name: "lib", link: "/tmp/outside"}, {name: "llama-server", body: "duplicate"}} {
		if err := os.WriteFile(file, makeArchive(t, server, bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := unpack(t.Context(), dir, file); !errors.Is(err, errArchive) {
			t.Errorf("unexpected archive result %v", err)
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: llamaVersion + "/llama-server", Size: unpackLimit + 1}); err != nil {
		t.Fatal(err)
	}
	gz.Close()
	if err := os.WriteFile(file, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(unpack(context.Background(), dir, file), errArchive) {
		t.Error("oversized entry")
	}
	if _, err := os.Stat(filepath.Join(dir, "escape")); !os.IsNotExist(err) {
		t.Error("path escaped")
	}
}
