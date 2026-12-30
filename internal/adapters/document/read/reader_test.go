package read

import (
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
)

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testReader(t *testing.T) *Reader {
	t.Helper()
	command := os.Getenv("SPROUT_TEST_DOC_READER")
	if command == "" {
		t.Skip("set SPROUT_TEST_DOC_READER to the pinned local decoder")
	}
	return New(command)
}

func TestDocumentRealRTFAndErrorBoundaries(t *testing.T) {
	r := testReader(t)
	text, err := r.Convert(t.Context(), []byte(`{\rtf1\ansi Hello \b Sprout\b0.}`), "rtf")
	if err != nil || text != "Hello **Sprout**.\n" {
		t.Fatal(text, err)
	}
	for _, hint := range []string{"", "docx", "pdf"} {
		text, err := r.Convert(t.Context(), []byte(`{\rtf1\ansi Content wins.}`), hint)
		if err != nil || !strings.Contains(text, "Content wins.") {
			t.Fatal(hint, text, err)
		}
	}
	for _, hint := range []string{"../rtf", "rtf;whoami", "/tmp/a", "a\x00b"} {
		if _, err := r.Convert(t.Context(), []byte("data"), hint); err == nil {
			t.Fatal("unsafe hint", hint)
		}
	}
	if _, err := r.Convert(t.Context(), bytes.Repeat([]byte{'x'}, documentcontract.MaxInput+1), "rtf"); err == nil {
		t.Fatal("oversize")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Convert(ctx, []byte(`{\rtf1 a}`), "rtf"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := r.Convert(t.Context(), []byte("not a pdf"), "pdf"); err == nil {
		t.Fatal("malformed accepted")
	}
}

func TestDocumentPinnedPublicCorpus(t *testing.T) {
	r := testReader(t)
	root := os.Getenv("SPROUT_TEST_DOC_CORPUS")
	if root == "" {
		t.Skip("set SPROUT_TEST_DOC_CORPUS to the fixture directory containing document-corpus.json")
	}
	manifest, err := os.ReadFile(filepath.Join(root, "document-corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct{ Files []struct{ Path string } }
	if err = json.Unmarshal(manifest, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, file := range corpus.Files {
		if !strings.HasPrefix(file.Path, "tests/fixtures/") {
			continue
		}
		t.Run(file.Path, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, file.Path))
			if err != nil {
				t.Fatal(err)
			}
			text, err := r.Convert(t.Context(), data, strings.TrimPrefix(filepath.Ext(file.Path), "."))
			if strings.Contains(file.Path, "--errors") {
				if err == nil {
					t.Fatal("abusive or unusable document accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			name := "snapshots__" + strings.ReplaceAll(strings.TrimPrefix(file.Path, "tests/fixtures/"), "/", "__") + ".snap"
			snapshot, err := os.ReadFile(filepath.Join(root, "tests/snapshots", name))
			if err != nil {
				t.Fatal(err)
			}
			_, body, ok := strings.Cut(strings.TrimPrefix(string(snapshot), "---\n"), "\n---\n")
			if file.Path == "tests/fixtures/pdf/text.pdf" {
				// anydoc's v0.1.7 snapshot predates the pdf-inspector 0.1.8
				// found in reference. That version preserves these two PDF marks.
				body = strings.Replace(body, "and struck runs.", "and <s>struck</s> runs.", 1)
				body = strings.Replace(body, "\nFootnote after an astral character.", "\n1 Footnote after an astral character.", 1)
			}
			if !ok || strings.TrimSpace(text) != strings.TrimSpace(body) {
				t.Fatalf("upstream snapshot differs: actual %d bytes, expected %d bytes", len(text), len(body))
			}
		})
	}
}
