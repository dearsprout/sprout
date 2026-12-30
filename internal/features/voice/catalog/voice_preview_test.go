package catalog

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestVoicePreviewCatalogFiles(t *testing.T) {
	// A 523.25 Hz sine wave encoded locally as mono 44.1 kHz MP3.
	sample, err := os.ReadFile("testdata/voice-preview.mp3")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	voices := NewVoices(home)
	dir := filepath.Join(home, "voices", "previews")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, content []byte) {
		t.Helper()
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "good.mp3"), sample)
	write(filepath.Join(dir, "truncated.mp3"), sample[:len(sample)-1])
	write(filepath.Join(dir, "header.mp3"), []byte("ID3\x04\x00\x00\x00\x00\x00\x00"))
	oversized := filepath.Join(dir, "large.mp3")
	write(oversized, sample)
	if err := os.Truncate(oversized, maxVoicePreviewBytes+1); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.mp3")
	write(outside, sample)
	if err := os.Symlink(outside, filepath.Join(dir, "outside.mp3")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, "voices", "catalog.json"), []byte(`{
		"voices":[
			{"id":"good","name":"Ready","previewFile":"good.mp3"},
			{"id":"missing","name":"Missing","previewFile":"not-there.mp3"},
			{"id":"truncated","name":"Truncated","previewFile":"truncated.mp3"},
			{"id":"header","name":"ID3 only","previewFile":"header.mp3"},
			{"id":"large","name":"Large","previewFile":"large.mp3"},
			{"id":"symlink","name":"External link","previewFile":"outside.mp3"},
			{"id":"relative","name":"Traversal","previewFile":"../outside.mp3"},
			{"id":"absolute","name":"External absolute","previewFile":"/tmp/outside.mp3"},
			{"id":"none","name":"No sample"}
		]
	}`))

	catalog := voices.Catalog()
	if catalog.Status != voiceAvailable || len(catalog.Voices) != 9 || catalog.Voices[0].Preview == nil {
		t.Fatalf("preview catalog = %+v", catalog)
	}
	for _, voice := range catalog.Voices[1:] {
		if voice.Preview != nil {
			t.Fatalf("unavailable sample advertised: %+v", voice)
		}
		if _, err := voices.Preview(voice.ID); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatalf("unavailable sample %s: %v", voice.ID, err)
		}
	}
	clip, err := voices.Preview("good")
	if err != nil || !bytes.Equal(clip.Content, sample) || clip.MediaType != "audio/mpeg" {
		t.Fatalf("valid sample: %s, %d bytes, %v", clip.MediaType, len(clip.Content), err)
	}
	if err := os.Remove(filepath.Join(dir, "good.mp3")); err != nil {
		t.Fatal(err)
	}
	if voices.Catalog().Voices[0].Preview != nil {
		t.Fatal("removed sample remained in the catalog")
	}
	if _, err := voices.Preview("good"); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("removed sample: %v", err)
	}
}

func TestVoicePreviewDirectoryCannotEscapeHome(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	voiceDir := filepath.Join(home, "voices")
	if err := os.Mkdir(voiceDir, 0700); err != nil {
		t.Fatal(err)
	}
	sample, err := os.ReadFile("testdata/voice-preview.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "sample.mp3"), sample, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(voiceDir, "previews")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(voiceDir, "catalog.json"), []byte(`{"voices":[{"id":"sample","name":"Sample","previewFile":"sample.mp3"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	voices := NewVoices(home)
	if voices.Catalog().Voices[0].Preview != nil {
		t.Fatal("outside preview root was advertised")
	}
	if _, err := voices.Preview("sample"); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("outside preview root: %v", err)
	}
}
