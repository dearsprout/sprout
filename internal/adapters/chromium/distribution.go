package chromium

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"sync/atomic"
)

const chromeVersion = "159.0.8154.112"

type distribution struct {
	platform, executable, digest string
	size                         int64
}

func release(target string) distribution {
	switch target {
	case "darwin/arm64":
		return distribution{"mac-arm64", "Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing", "5e17989f49537c43cc79c976d395f59fdae24d3e5c819922fd7ead662d9ad743", 201509367}
	case "linux/amd64":
		return distribution{"linux64", "chrome", "6b10f4a9d82f26bff4c2ad4884f3ff955245de7cd8c9ec0745eee485fdd2f4eb", 209036698}
	}
	return distribution{}
}

func (d distribution) folder() string { return "chrome-" + d.platform }
func (d distribution) url() string {
	return "https://storage.googleapis.com/chrome-for-testing-public/" + chromeVersion + "/" + d.platform + "/" + d.folder() + ".zip"
}

var (
	errDownload = errors.New("浏览器下载失败")
	errDigest   = errors.New("浏览器安装包大小或 SHA-256 校验失败")
	errArchive  = errors.New("浏览器安装包解压失败")
	errStorage  = errors.New("无法写入浏览器私有目录")
)

type progressWriter struct{ n *atomic.Int64 }

func (w progressWriter) Write(p []byte) (int, error) { w.n.Add(int64(len(p))); return len(p), nil }

func (d distribution) download(ctx context.Context, rt http.RoundTripper, stage *os.Root, progress *atomic.Int64) error {
	if d.size == 0 || rt == nil {
		return errDownload
	}
	client := http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url(), nil)
	if err != nil {
		return errDownload
	}
	resp, err := client.Do(req)
	if err != nil {
		return errDownload
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errDownload
	}
	if resp.ContentLength >= 0 && resp.ContentLength != d.size {
		return errDigest
	}
	file, err := stage.OpenFile("chrome.zip", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return errStorage
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash, progressWriter{progress}), io.LimitReader(resp.Body, d.size+1))
	if err != nil {
		return errDownload
	}
	if n != d.size || hex.EncodeToString(hash.Sum(nil)) != d.digest {
		return errDigest
	}
	archive, err := zip.NewReader(file, n)
	if err != nil || d.extract(ctx, stage, archive) != nil {
		return errArchive
	}
	return nil
}

// Write regular files before any links. The signed macOS bundle uses relative
// framework links, which must stay within the single published directory.
func (d distribution) extract(ctx context.Context, stage *os.Root, archive *zip.Reader) error {
	if len(archive.File) > 12000 {
		return errArchive
	}
	remaining := int64(1 << 30)
	links := map[string]string{}
	for _, entry := range archive.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := strings.TrimSuffix(entry.Name, "/")
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || name != d.folder() && !strings.HasPrefix(name, d.folder()+"/") || entry.UncompressedSize64 > uint64(remaining) {
			return errArchive
		}
		remaining -= int64(entry.UncompressedSize64)
		if entry.FileInfo().IsDir() {
			if err := stage.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		if err := stage.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		if entry.Mode().Type() == fs.ModeSymlink {
			if entry.UncompressedSize64 > 512 {
				return errArchive
			}
			r, err := entry.Open()
			if err != nil {
				return err
			}
			raw, err := io.ReadAll(io.LimitReader(r, 513))
			r.Close()
			target := string(raw)
			if err != nil || target == "." || !fs.ValidPath(target) || strings.Contains(target, "\\") {
				return errArchive
			}
			links[name] = target
			continue
		}
		if !entry.Mode().IsRegular() {
			return errArchive
		}
		if err := extractFile(stage, name, entry); err != nil {
			return err
		}
	}
	for name, target := range links {
		if err := stage.Symlink(target, name); err != nil {
			return err
		}
	}
	info, err := stage.Lstat(path.Join(d.folder(), d.executable))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0700 {
		return errArchive
	}
	return nil
}
func extractFile(root *os.Root, name string, entry *zip.File) error {
	r, err := entry.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	mode := fs.FileMode(0600)
	if entry.Mode().Perm()&0111 != 0 {
		mode = 0700
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, int64(entry.UncompressedSize64)+1))
	closeErr := f.Close()
	if err != nil || n != int64(entry.UncompressedSize64) {
		return errArchive
	}
	return closeErr
}
