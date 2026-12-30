package files

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	documentread "github.com/dearsprout/sprout/internal/adapters/document/read"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIndependentDocumentCacheCorruptionRejected(t *testing.T) {
	decoder := os.Getenv("SPROUT_INDEPENDENT_DOCUMENT_READER")
	if decoder == "" {
		t.Skip("real pinned decoder not selected")
	}
	s, root, private := testService(t)
	s.documentCache = t.TempDir()
	s.documents = documentread.New(decoder)
	put(t, s, "cache.rtf", `{\rtf1 Original independent content}`)
	if _, err := s.ReadContentForModel(t.Context(), "s", "cache.rtf", 1, 20); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(s.documentCache, "model-doc-*"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var cache map[string]any
	if err = json.Unmarshal(raw, &cache); err != nil {
		t.Fatal(err)
	}
	cache["markdown"] = "CORRUPTED CACHE"
	raw, err = json.Marshal(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(files[0], raw, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, private, nil, WithDocumentCache(s.documentCache), WithDocumentReader(documentread.New(filepath.Join(t.TempDir(), "missing"))))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.ReadContentForModel(t.Context(), "s", "cache.rtf", 1, 20)
	if !errors.Is(err, workspacefs.ErrConflict) || got.Text != "" {
		t.Fatal("corrupted document cache accepted", got, err)
	}
}

func independentDocumentZIP(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range parts {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestIndependentDocumentSyntheticPackagesAndResourceLimit(t *testing.T) {
	decoder := os.Getenv("SPROUT_INDEPENDENT_DOCUMENT_READER")
	if decoder == "" {
		t.Skip("real pinned decoder not selected")
	}
	s, root, _ := testService(t)
	s.documentCache = t.TempDir()
	s.documents = documentread.New(decoder)
	for name, parts := range map[string]map[string]string{
		"sample.docx": {"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Independent document marker</w:t></w:r></w:p></w:body></w:document>`},
		"sample.odt":  {"mimetype": "application/vnd.oasis.opendocument.text", "content.xml": `<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>Independent document marker</text:p></office:text></office:body></office:document-content>`},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(root, name), independentDocumentZIP(t, parts), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := s.ReadContentForModel(t.Context(), "s", name, 1, 2000)
			if err != nil || !strings.Contains(got.Text, "Independent document marker") {
				t.Fatal(got, err)
			}
		})
	}
	deep := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` + strings.Repeat("<w:p>", 300) + strings.Repeat("</w:p>", 300) + `</w:document>`
	data := independentDocumentZIP(t, map[string]string{"word/document.xml": deep})
	_, err := s.documents.Convert(t.Context(), data, "docx")
	var conversion *documentcontract.Error
	if !errors.As(err, &conversion) || conversion.Code != "resourceLimit" {
		t.Fatal("XML depth did not return resource limit", err)
	}
	// A URI in a DTD must never load its target into the converted text.
	secretPath := filepath.Join(t.TempDir(), "synthetic-sentinel.txt")
	if err = os.WriteFile(secretPath, []byte("INDEPENDENT_LOCAL_SENTINEL"), 0600); err != nil {
		t.Fatal(err)
	}
	xxe := `<!DOCTYPE x [<!ENTITY ext SYSTEM "file://` + secretPath + `">]><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>marker &ext;</w:t></w:r></w:p></w:body></w:document>`
	text, err := s.documents.Convert(t.Context(), independentDocumentZIP(t, map[string]string{"word/document.xml": xxe}), "docx")
	if strings.Contains(text, "INDEPENDENT_LOCAL_SENTINEL") {
		t.Fatal("XML entity loaded a local file")
	}
	if err != nil {
		t.Log("DTD rejected:", err)
	}
}

func TestIndependentDocumentUnavailableAndCancellation(t *testing.T) {
	r := documentread.New(filepath.Join(t.TempDir(), "missing-decoder"))
	if _, err := r.Convert(t.Context(), []byte(`{\rtf1 test}`), "rtf"); !errors.Is(err, documentcontract.ErrUnavailable) {
		t.Errorf("missing installed component misclassified: %v", err)
	}
	script := filepath.Join(t.TempDir(), "slow-decoder")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec /bin/sleep 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := documentread.New(script).Convert(ctx, []byte("data"), "rtf")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatal("decoder cancellation not bounded", err, time.Since(start))
	}
}

func TestIndependentImageSnapshotIsolationAndRestart(t *testing.T) {
	s, root, private := testService(t)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 5, 3))); err != nil {
		t.Fatal(err)
	}
	original := append([]byte(nil), b.Bytes()...)
	if err := os.WriteFile(filepath.Join(root, "actual.dat"), original, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := s.ReadContentForModel(t.Context(), "session-a", "actual.dat", 1, 1)
	if err != nil || len(result.Images) != 1 || len(result.Images[0].Data) != 0 {
		t.Fatal(result, err)
	}
	ref := result.Images[0]
	if _, err = s.ResolveModelImage(t.Context(), "session-b", ref); err == nil {
		t.Fatal("cross-session snapshot accepted")
	}
	if _, err = s.ReadContentForModel(t.Context(), "session-a", "actual.dat", 2, 1); !errors.Is(err, workspacefs.ErrInvalid) {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(root, "actual.dat")); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, private, nil, WithDocumentCache(s.documentCache))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	hydrated, err := reopened.ResolveModelImage(t.Context(), "session-a", ref)
	if err != nil || !bytes.Equal(hydrated.Data, original) {
		t.Fatal("lost snapshot after source deletion", err)
	}
	changed := ref
	changed.Width++
	if _, err = reopened.ResolveModelImage(t.Context(), "session-a", changed); err == nil {
		t.Fatal("metadata mismatch accepted")
	}
	snapshot := filepath.Join(private, "images", imageKey("session-a", ref.SHA256))
	info, err := os.Stat(snapshot)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	original[len(original)-1] ^= 1
	if err = os.WriteFile(snapshot, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.ResolveModelImage(t.Context(), "session-a", ref); err == nil {
		t.Fatal("corruption accepted")
	}
	if err = os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	syntheticTarget := filepath.Join(t.TempDir(), "snapshot-target.png")
	if err = os.WriteFile(syntheticTarget, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(syntheticTarget, snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.ResolveModelImage(t.Context(), "session-a", ref); err == nil {
		t.Fatal("symlink accepted")
	}
	if err = os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	if err = os.Link(syntheticTarget, snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.ResolveModelImage(t.Context(), "session-a", ref); err == nil {
		t.Fatal("hard link accepted")
	}
}

func TestIndependentDocumentRealDecoderCacheAndFailures(t *testing.T) {
	decoder := os.Getenv("SPROUT_INDEPENDENT_DOCUMENT_READER")
	if decoder == "" {
		t.Skip("set SPROUT_INDEPENDENT_DOCUMENT_READER to test the real pinned binary")
	}
	s, root, private := testService(t)
	s.documentCache = t.TempDir()
	s.documents = documentread.New(decoder)
	put(t, s, "report.rtf", `{\rtf1\ansi First independent line\par Second independent line\par Third independent line}`)
	result, err := s.ReadContentForModel(t.Context(), "s", "report.rtf", 1, 2000)
	if err != nil || !strings.Contains(result.Text, "First independent line") || !strings.Contains(result.Text, "Third independent line") || len(result.Images) != 0 {
		t.Fatal(result, err)
	}
	reopened, err := Open(root, private, nil, WithDocumentCache(s.documentCache), WithDocumentReader(documentread.New(filepath.Join(t.TempDir(), "missing"))))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	again, err := reopened.ReadContentForModel(t.Context(), "s", "report.rtf", 1, 2000)
	if err != nil || again.Text != result.Text {
		t.Fatal("private cache not reused after restart", again, err)
	}
	if _, err = reopened.ReadContentForModel(t.Context(), "other", "report.rtf", 1, 2000); !errors.Is(err, documentcontract.ErrUnavailable) {
		t.Fatal("cache leaked sessions", err)
	}
	put(t, s, "broken.pdf", "%PDF-broken")
	if _, err = s.ReadContentForModel(t.Context(), "s", "broken.pdf", 1, 20); err == nil {
		t.Fatal("malformed document accepted")
	}
	if _, err = s.ModifyForModel(t.Context(), modelWrite("s", "erase", "broken.pdf", "erase", "overwrite")); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("failed conversion authorized overwrite", err)
	}
	put(t, s, "bad.png", "plain text")
	if _, err = s.ReadContentForModel(t.Context(), "s", "bad.png", 1, 20); err == nil {
		t.Fatal("bad image accepted as text")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.ReadContentForModel(ctx, "s", "report.rtf", 1, 20); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type countingReader int

func (n *countingReader) Convert(context.Context, []byte, string) (string, error) {
	*n++
	return "parsed", nil
}

func TestDocumentCacheCanBeRemoved(t *testing.T) {
	var reader countingReader
	work, cache := t.TempDir(), filepath.Join(t.TempDir(), "documents")
	s, err := Open(t.TempDir(), work, nil, WithDocumentCache(cache), WithDocumentReader(&reader))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	put(t, s, "note.rtf", `{\rtf1 sample}`)
	for i, want := range []countingReader{1, 1, 2} {
		if i == 2 {
			if err := os.RemoveAll(cache); err != nil {
				t.Fatal(err)
			}
		}
		read, err := s.ReadContentForModel(t.Context(), "s", "note.rtf", 1, 20)
		if err != nil || !strings.Contains(read.Text, "parsed") || reader != want {
			t.Fatal(i, reader, err)
		}
	}
	for _, pattern := range []string{filepath.Join(cache, "model-doc-*"), filepath.Join(work, "receipts", "model-read-*")} {
		if files, err := filepath.Glob(pattern); err != nil || len(files) != 1 {
			t.Fatal(pattern, err)
		}
	}
	if entries, err := os.ReadDir(work); err != nil || len(entries) != 2 {
		t.Fatal("unexpected data in work", err)
	}
}

func TestBuildWithoutReaderRejectsCachedDocument(t *testing.T) {
	s, root, private := testService(t)
	s.documentCache = t.TempDir()
	var reader countingReader
	s.documents = &reader
	put(t, s, "report.pdf", "%PDF-sample")
	if _, err := s.ReadContentForModel(t.Context(), "s", "report.pdf", 1, 20); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, private, nil, WithDocumentCache(s.documentCache), WithDocumentReader(documentread.Embedded(t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !errors.Is(documentread.Available(), documentcontract.ErrNotIncluded) {
		t.Skip("requires a build without an embedded reader")
	}
	if got, err := reopened.ReadContentForModel(t.Context(), "s", "report.pdf", 1, 20); !errors.Is(err, documentcontract.ErrNotIncluded) || got.Text != "" {
		t.Fatal(got, err)
	}
}
