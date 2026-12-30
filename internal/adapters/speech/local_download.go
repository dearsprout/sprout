package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
)

const (
	llamaVersion  = "llama-b13718"
	modelRevision = "b98bf4381df3b400b929dcaff0dc83b6dafe221b"
	modelName     = "Qwen3-ASR-0.6B-Q8_0.gguf"
	projectorName = "mmproj-" + modelName
)

type asset struct {
	name string
	size int64
	hash string
	urls []string
}

func assets() []asset {
	const ms = "https://modelscope.cn/models/ggml-org/Qwen3-ASR-0.6B-GGUF/resolve/master/"
	const hf = "https://huggingface.co/ggml-org/Qwen3-ASR-0.6B-GGUF/resolve/" + modelRevision + "/"
	const archive = llamaVersion + "-bin-macos-arm64.tar.gz"
	return []asset{
		{archive, 17924462, "51e7cdb802fd2cf885bee0ef85ae0af97c4d39527b25d0cc19825ac86fbfd852", []string{"https://github.com/ggml-org/llama.cpp/releases/download/b13718/" + archive}},
		{modelName, 804749536, "05c9e10cecb37f6fc0cac0e786195dba82f12c15021f0b8a09473dbf3b6f090d", []string{ms + modelName, hf + modelName}},
		{projectorName, 214392544, "3b5e371a03e7d14bc1b5a66f38ff3c5eec3a99b3f96deb72b3814da9adafb16d", []string{ms + projectorName, hf + projectorName}},
	}
}

func downloadClient(route network.Route) *http.Client {
	transport := &http.Transport{DisableCompression: true, DisableKeepAlives: true, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	if route != nil {
		transport.DialContext = route.DialContext
	} else {
		transport.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, network.ErrBlocked }
	}
	return &http.Client{Transport: transport, Timeout: 30 * time.Minute, CheckRedirect: downloadRedirect}
}

func downloadRedirect(req *http.Request, via []*http.Request) error {
	host := strings.ToLower(req.URL.Hostname())
	if len(via) >= 8 || req.URL.Scheme != "https" || req.URL.User != nil || (req.URL.Port() != "" && req.URL.Port() != "443") || !network.ValidHost(host) {
		return network.ErrBlocked
	}
	var domains []string
	switch via[0].URL.Hostname() {
	case "github.com":
		domains = []string{"github.com", "githubusercontent.com"}
	case "huggingface.co":
		domains = []string{"huggingface.co", "hf.co"}
	case "modelscope.cn":
		domains = []string{"modelscope.cn", "modelscope.com", "aliyuncs.com", "alicdn.com"}
	}
	for _, domain := range domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			req.Header = make(http.Header)
			if r := via[0].Header.Get("Range"); r != "" {
				req.Header.Set("Range", r)
			}
			return nil
		}
	}
	return network.ErrBlocked
}

var (
	errDisk        = errors.New("本机听写目录无法读写")
	errSpace       = errors.New("磁盘空间不足，请清理后重试")
	errHash        = errors.New("文件校验失败")
	errInterrupted = errors.New("下载中断，请检查网络后重试")
)

func freeSpace(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, errDisk
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

func regularSize(path string) int64 {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	return fi.Size()
}

type installer struct {
	dir      string
	files    []asset
	client   *http.Client
	free     func(string) (int64, error)
	progress func(string, int64)
}

func (i *installer) downloaded() int64 {
	var n int64
	for _, a := range i.files {
		p := filepath.Join(i.dir, a.name)
		n += min(a.size, max(regularSize(p), regularSize(p+".part")))
	}
	return n
}

func (i *installer) install(ctx context.Context) error {
	for _, dir := range []string{filepath.Dir(i.dir), i.dir} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return errDisk
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
			return errDisk
		}
	}
	var total int64
	for _, a := range i.files {
		total += a.size
	}
	free, err := i.free(i.dir)
	if err != nil {
		return err
	}
	if free < total-i.downloaded()+unpackLimit {
		return errSpace
	}
	for _, a := range i.files {
		if err := i.ensure(ctx, a); err != nil {
			return fmt.Errorf("%s：%w", a.name, err)
		}
	}
	return unpack(ctx, i.dir, filepath.Join(i.dir, i.files[0].name))
}

func (i *installer) ensure(ctx context.Context, a asset) error {
	path := filepath.Join(i.dir, a.name)
	part := path + ".part"
	for _, p := range []string{path, part} {
		if st, err := os.Lstat(p); err == nil {
			if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
				return errDisk
			}
			if st.Size() == a.size {
				i.progress(data.Verifying, i.downloaded())
				err = verify(ctx, p, a.hash)
				if err == nil {
					if p == part && os.Rename(part, path) != nil {
						return errDisk
					}
					return nil
				}
				if !errors.Is(err, errHash) {
					return err
				}
			} else if p == part && st.Size() < a.size {
				continue
			}
			if os.Remove(p) != nil {
				return errDisk
			}
		} else if !os.IsNotExist(err) {
			return errDisk
		}
	}
	var last error
	for attempt := 0; attempt < max(3, 2*len(a.urls)); attempt++ {
		if attempt >= len(a.urls) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		free, err := i.free(i.dir)
		if err != nil {
			return err
		}
		if free < a.size-regularSize(part)+unpackLimit {
			return errSpace
		}
		url := a.urls[attempt%len(a.urls)]
		i.progress(data.Downloading, i.downloaded())
		last = i.fetch(ctx, url, part, a.size)
		if last == nil {
			i.progress(data.Verifying, i.downloaded())
			last = verify(ctx, part, a.hash)
		}
		if last == nil {
			if os.Rename(part, path) != nil {
				return errDisk
			}
			return nil
		}
		if errors.Is(last, errDisk) || errors.Is(last, errSpace) {
			return last
		}
		if errors.Is(last, errHash) {
			if err := os.Remove(part); err != nil && !os.IsNotExist(err) {
				return errDisk
			}
			i.progress(data.Downloading, i.downloaded())
		}
	}
	return last
}

func verify(ctx context.Context, path, want string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errDisk
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, contextReader{ctx, f}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errDisk
	}
	if hex.EncodeToString(hash.Sum(nil)) != want {
		return errHash
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (i *installer) fetch(ctx context.Context, url, part string, size int64) error {
	start := regularSize(part)
	base := i.downloaded() - start
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errInterrupted
	}
	if start > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
	}
	res, err := i.client.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, network.ErrAddressBlocked), errors.Is(err, network.ErrBlocked):
			return errors.New("下载地址被网络策略拦截")
		case errors.Is(err, network.ErrProxy):
			return errors.New("下载代理连接失败")
		case errors.Is(err, network.ErrDNS):
			return errors.New("下载地址解析失败")
		}
		return errInterrupted
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		start = 0
	case http.StatusPartialContent:
		if res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, size-1, size) {
			return errHash
		}
	case http.StatusRequestedRangeNotSatisfiable:
		return errHash
	default:
		return fmt.Errorf("下载失败（HTTP %d）", res.StatusCode)
	}
	if res.ContentLength > size-start {
		return errHash
	}
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return errDisk
	}
	defer f.Close()
	if start == 0 && f.Truncate(0) != nil {
		return errDisk
	}
	if _, err = f.Seek(start, io.SeekStart); err != nil {
		return errDisk
	}
	buf := make([]byte, 128<<10)
	idle := time.AfterFunc(45*time.Second, cancel)
	defer idle.Stop()
	for {
		n, e := res.Body.Read(buf)
		if n > 0 {
			idle.Reset(45 * time.Second)
			if start+int64(n) > size {
				return errHash
			}
			if _, err = f.Write(buf[:n]); err != nil {
				if errors.Is(err, syscall.ENOSPC) {
					return errSpace
				}
				return errDisk
			}
			start += int64(n)
			i.progress(data.Downloading, base+start)
		}
		if e == io.EOF && start == size {
			return nil
		}
		if e != nil {
			return errInterrupted
		}
	}
}

// LocalRelease describes exactly the pinned files used by the downloader.
func LocalRelease() (string, int64) {
	var total int64
	for _, a := range assets() {
		total += a.size
	}
	return llamaVersion + " / " + modelRevision[:12], total
}
