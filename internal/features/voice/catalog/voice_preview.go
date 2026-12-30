package catalog

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const (
	voicePreviewMediaType = "audio/mpeg"
	maxVoicePreviewBytes  = 1 << 20
)

type VoicePreview struct {
	URL       string `json:"url"`
	MediaType string `json:"mediaType"`
}

type VoicePreviewAudio struct {
	Content    []byte
	MediaType  string
	ModifiedAt time.Time
}

// Preview reads a configured sample independently of playback and preferences.
func (s *Voices) Preview(id string, provider ...string) (VoicePreviewAudio, error) {
	if !voiceIDPattern.MatchString(id) {
		return VoicePreviewAudio{}, fmt.Errorf("%w: invalid voice ID", recorderr.ErrInvalid)
	}
	catalog, status, _ := s.readCatalog(provider...)
	if status == voiceUnknown {
		return VoicePreviewAudio{}, ErrVoiceCatalogUnknown
	}
	option, ok := catalog.find(id)
	if !ok || !validPreviewFilename(option.PreviewFile) {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	root, err := s.openPreviews()
	if err != nil {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	defer root.Close()
	var scratch []byte
	return readVoicePreview(root, option.PreviewFile, &scratch)
}

func (s *Voices) openPreviews() (*os.Root, error) {
	home, err := os.OpenRoot(filepath.Clean(s.home))
	if err != nil {
		return nil, err
	}
	defer home.Close()
	voices, err := home.OpenRoot("voices")
	if err != nil {
		return nil, err
	}
	defer voices.Close()
	info, err := voices.Lstat("previews")
	if err != nil || !info.IsDir() {
		return nil, os.ErrNotExist
	}
	return voices.OpenRoot("previews")
}

func validPreviewFilename(name string) bool {
	ext := filepath.Ext(name)
	return strings.EqualFold(ext, ".mp3") && voiceIDPattern.MatchString(strings.TrimSuffix(name, ext))
}

func readVoicePreview(root *os.Root, name string, scratch *[]byte) (VoicePreviewAudio, error) {
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxVoicePreviewBytes {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	file, err := root.Open(name)
	if err != nil {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() < 1 || opened.Size() > maxVoicePreviewBytes {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	size := int(opened.Size())
	if cap(*scratch) < size {
		*scratch = make([]byte, size)
	}
	content := (*scratch)[:size]
	if _, err := io.ReadFull(file, content); err != nil {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	var extra [1]byte
	if n, err := file.Read(extra[:]); n != 0 || err != io.EOF || !media.ValidMP3(content) {
		return VoicePreviewAudio{}, recorderr.ErrNotFound
	}
	return VoicePreviewAudio{Content: content, MediaType: voicePreviewMediaType, ModifiedAt: opened.ModTime()}, nil
}
