package files

import (
	"bytes"
	"encoding/json"
	"errors"
	documentread "github.com/dearsprout/sprout/internal/adapters/document/read"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelImageSnapshotAndMimeDetection(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "gif"} {
		t.Run(format, func(t *testing.T) {
			s, root, private := testService(t)
			pic := image.NewNRGBA(image.Rect(0, 0, 2, 3))
			pic.Set(0, 0, color.NRGBA{R: 255, A: 255})
			var b bytes.Buffer
			switch format {
			case "png":
				_ = png.Encode(&b, pic)
			case "jpeg":
				_ = jpeg.Encode(&b, pic, nil)
			case "gif":
				_ = gif.Encode(&b, pic, nil)
			}
			if err := os.WriteFile(filepath.Join(root, "picture.pdf"), b.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			read, err := s.ReadContentForModel(t.Context(), "a", "picture.pdf", 1, 10)
			if err != nil || len(read.Images) != 1 || read.Images[0].Data != nil {
				t.Fatal(read, err)
			}
			if format == "gif" && !strings.Contains(read.Text, "first frame") {
				t.Fatal(read.Text)
			}
			encoded, _ := json.Marshal(read.Images)
			if bytes.Contains(encoded, []byte("base64")) || len(encoded) > 400 {
				t.Fatal("inline pixels persisted")
			}
			if err = s.Delete("picture.pdf", false); err != nil {
				t.Fatal(err)
			}
			other, err := Open(root, private, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			resolved, err := other.ResolveModelImage(t.Context(), "a", read.Images[0])
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = image.Decode(bytes.NewReader(resolved.Data)); err != nil {
				t.Fatal(err)
			}
			if _, err = other.ResolveModelImage(t.Context(), "b", read.Images[0]); err == nil {
				t.Fatal("cross-session image")
			}
		})
	}
}

func TestModelDocumentPagingAndStaleOverwrite(t *testing.T) {
	command := os.Getenv("SPROUT_TEST_DOC_READER")
	if command == "" {
		t.Skip("requires pinned document reader")
	}
	root, private := t.TempDir(), t.TempDir()
	s, err := Open(root, private, nil, WithDocumentCache(t.TempDir()), WithDocumentReader(documentread.New(command)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	body := `{\rtf1\ansi First paragraph.\par Second paragraph.\par Third paragraph.}`
	put(t, s, "note.rtf", body)
	read, err := s.ReadContentForModel(t.Context(), "a", "note.rtf", 1, 1)
	if err != nil || !strings.Contains(read.Text, "First paragraph.") || !strings.Contains(read.Text, "offset=2") {
		t.Fatal(read, err)
	}
	reopened, err := Open(root, private, nil, WithDocumentCache(s.documentCache), WithDocumentReader(documentread.New(filepath.Join(t.TempDir(), "missing"))))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	// The saved conversion is usable after restart even if the helper is absent.
	page, err := reopened.ReadContentForModel(t.Context(), "a", "note.rtf", 2, 20)
	if err != nil || !strings.Contains(page.Text, "Third paragraph.") {
		t.Fatal(page, err)
	}
	if _, err = reopened.ReadContentForModel(t.Context(), "b", "note.rtf", 1, 20); !errors.Is(err, documentcontract.ErrUnavailable) {
		t.Fatal("cross-session cache", err)
	}
	if err = os.WriteFile(filepath.Join(root, "note.rtf"), []byte(body+"changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ModifyForModel(t.Context(), modelWrite("a", "overwrite", "note.rtf", "erase", "overwrite")); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal(err)
	}
}

func TestModelWebPContent(t *testing.T) {
	fixture := os.Getenv("SPROUT_TEST_WEBP")
	if fixture == "" {
		t.Skip("set SPROUT_TEST_WEBP to a local WebP decoder fixture")
	}
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	s, root, _ := testService(t)
	if err = os.WriteFile(filepath.Join(root, "renamed.txt"), data, 0600); err != nil {
		t.Fatal(err)
	}
	read, err := s.ReadContentForModel(t.Context(), "s", "renamed.txt", 1, 2000)
	if err != nil || len(read.Images) != 1 || read.Images[0].MediaType != "image/webp" {
		t.Fatal(read, err)
	}
	img, err := s.ResolveModelImage(t.Context(), "s", read.Images[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Data, data) {
		t.Fatal("WebP source changed")
	}
	if _, format, err := image.Decode(bytes.NewReader(img.Data)); err != nil || format != "webp" {
		t.Fatal(format, err)
	}
}
