package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	_ "golang.org/x/image/webp"
)

const MaxImageSize = 8 << 20
const assetPrefix = "assets/avatar/"

type Assets struct {
	directory   string
	previewMu   sync.Mutex
	previewPath string
	previewSize int
	previewData []byte
}

// PreparedImage holds validated encoded bytes ready to persist as an avatar.
type PreparedImage struct {
	ThemeColor string
	data       []byte
	name       string
	stem       string
}

func NewAssets(home string) *Assets {
	return &Assets{directory: filepath.Join(home, filepath.FromSlash(assetPrefix))}
}

func (a *Assets) SaveImage(reader io.Reader) (path, stem string, err error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxImageSize+1))
	if err != nil {
		return "", "", err
	}
	prepared, err := PrepareImage(data)
	if err != nil {
		return "", "", err
	}
	return a.SavePreparedImage(prepared)
}

// PrepareImage validates encoded bytes. The input must stay unchanged until saved.
func PrepareImage(data []byte) (PreparedImage, error) {
	if len(data) > MaxImageSize {
		return PreparedImage{}, fmt.Errorf("%w: avatar image exceeds 8 MiB", recorderr.ErrInvalid)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
		return PreparedImage{}, fmt.Errorf("%w: avatar must be a PNG, JPEG, GIF or WebP up to 4096 × 4096", recorderr.ErrInvalid)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return PreparedImage{}, fmt.Errorf("%w: avatar image could not be decoded", recorderr.ErrInvalid)
	}
	stem := fmt.Sprintf("%x", sha256.Sum256(data))
	return PreparedImage{ThemeColor: avatarTheme(img), data: data, name: stem + "." + format, stem: stem}, nil
}

func (a *Assets) SavePreparedImage(img PreparedImage) (path, stem string, err error) {
	if img.name == "" {
		return "", "", fmt.Errorf("%w: avatar image was not prepared", recorderr.ErrInvalid)
	}
	filename := filepath.Join(a.directory, img.name)
	// Identical uploads share an immutable, content-addressed object.
	if info, err := os.Lstat(filename); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(img.data)) {
		return assetPrefix + img.name, img.stem, nil
	}
	if err := os.MkdirAll(a.directory, 0700); err != nil {
		return "", "", err
	}
	if err := WriteAtomic(filename, img.data); err != nil {
		return "", "", err
	}
	return assetPrefix + img.name, img.stem, nil
}

func (a *Assets) OpenImage(path string) (MediaFile, string, error) {
	file, mime, err := a.OpenMedia(path)
	if err == nil && !strings.HasPrefix(mime, "image/") {
		file.Close()
		return nil, "", os.ErrNotExist
	}
	return file, mime, err
}

func (a *Assets) openUploadedMedia(path string) (*os.File, string, error) {
	name, ok := strings.CutPrefix(path, assetPrefix)
	mime := imageMIME(name)
	if strings.HasPrefix(name, "motion/") && strings.HasSuffix(name, ".mp4") {
		mime = "video/mp4"
	}
	if !ok || !filepath.IsLocal(filepath.FromSlash(name)) || mime == "" {
		return nil, "", os.ErrNotExist
	}
	root, err := os.OpenRoot(a.directory)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, "", err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, "", os.ErrNotExist
	}
	return file, mime, nil
}

func imageMIME(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpeg", ".jpg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}

// Keep candidate-owned clips and their extra stills separate from shared
// portrait uploads. Content-addressed names also serve as immutable revisions.
func (a *Assets) SaveMotion(id string, body []byte, video bool) (string, error) {
	if !candidateDirectory(id) {
		return "", recorderr.ErrInvalid
	}
	name := fmt.Sprintf("%x.mp4", sha256.Sum256(body))
	if !video {
		img, err := PrepareImage(body)
		if err != nil {
			return "", err
		}
		name = img.name
	}
	dir := filepath.Join(a.directory, "motion", id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := WriteAtomic(filepath.Join(dir, name), body); err != nil {
		return "", err
	}
	return assetPrefix + "motion/" + id + "/" + name, nil
}

// CandidateDigests accepts only the content-addressed locations written by
// SaveMotion and SavePreparedImage. A still can be a shared main or work image.
func (a *Assets) CandidateDigests(id string, file data.MotionFile) (video, still string) {
	if !candidateDirectory(id) || imageMIME(file.Frame) == "" {
		return "", ""
	}
	dir := assetPrefix + "motion/" + id + "/"
	video = strings.TrimSuffix(filepath.Base(file.Video), ".mp4")
	frame := filepath.Base(file.Frame)
	still = strings.TrimSuffix(frame, filepath.Ext(frame))
	if file.Video != dir+video+".mp4" || (file.Frame != dir+frame && file.Frame != assetPrefix+frame) {
		return "", ""
	}
	for _, digest := range []string{video, still} {
		if len(digest) != 2*sha256.Size {
			return "", ""
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return "", ""
		}
	}
	return video, still
}

func candidateDirectory(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (a *Assets) RemoveMotion(id string) error {
	if !candidateDirectory(id) {
		return recorderr.ErrInvalid
	}
	root, err := os.OpenRoot(a.directory)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(filepath.Join("motion", id))
}
