package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	setupdata "github.com/dearsprout/sprout/internal/features/setup/contract"
)

const maxArchive = 64 << 20

var (
	ErrExternalInstall = errors.New("只有内置连接器可以声明 cli.install")
	changedCLI         = Status{UnavailableReason: "连接器清单已变化，请重新加载服务"}
	releaseVersion     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

type Archive struct {
	Size   int64  `yaml:"size"`
	URL    string `yaml:"url"`
	SHA256 string `yaml:"sha256"`
	Path   string `yaml:"path"`
}

type Install struct {
	Name, Version string
	Platforms     map[string]Archive
}

func (o *Options) SetInstall(binary string, i *Install) error {
	invalid := errors.New("cli.install 需要固定版本、官方下载地址、下载大小、SHA-256 和程序路径")
	if strings.TrimSpace(i.Name) == "" || len(i.Name) > 100 || strings.ContainsFunc(i.Name, unicode.IsControl) || !releaseVersion.MatchString(i.Version) || len(i.Platforms) == 0 {
		return invalid
	}
	for platform, a := range i.Platforms {
		u, err := url.Parse(a.URL)
		digest, e := hex.DecodeString(a.SHA256)
		if !slices.Contains([]string{"darwin/arm64", "darwin/amd64", "linux/arm64", "linux/amd64"}, platform) ||
			err != nil || !releaseURL(u) || u.RawQuery != "" || u.Fragment != "" || (!strings.HasSuffix(u.Path, ".zip") && !strings.HasSuffix(u.Path, ".tar.gz")) ||
			a.Size <= 0 || a.Size > maxArchive || e != nil || len(digest) != sha256.Size || !archivePath(a.Path) || path.Base(a.Path) != binary {
			return invalid
		}
	}
	o.install = i
	return nil
}

func releaseURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil && (u.Port() == "" || u.Port() == "443")
}

type cliInstaller struct {
	progress  atomic.Int64
	transport http.RoundTripper
	mu        sync.Mutex
	running   bool
	failure   string
}

func (r *Runtime) archive() (Archive, bool) {
	if r.Options.install == nil {
		return Archive{}, false
	}
	a, ok := r.Options.install.Platforms[runtime.GOOS+"/"+runtime.GOARCH]
	return a, ok
}

func (r *Runtime) missing() Status {
	if _, ok := r.archive(); !ok {
		return Status{UnavailableReason: fmt.Sprintf("没有找到 %s，请先在运行 Sprout 的电脑上安装", r.Binary)}
	}
	r.installer.mu.Lock()
	defer r.installer.mu.Unlock()
	return r.installStatusLocked()
}

func (r *Runtime) installStatusLocked() Status {
	info := &cc.Installation{Name: r.Options.install.Name, State: "missing"}
	if r.installer.running {
		info.State = "installing"
	} else if r.installer.failure != "" {
		info.State, info.Error = "failed", r.installer.failure
	}
	return Status{UnavailableReason: "需要先安装 " + info.Name, Installation: info}
}

// Installation is independent of the HTTP request and never occupies the
// command gate during downloads. A duplicate click observes the same attempt.
func (r *Runtime) BeginInstall(ctx context.Context, notify func()) (Status, bool, error) {
	a, ok := r.archive()
	if !ok {
		return Status{}, false, cc.ErrNotFound
	}
	if ctx.Err() != nil || r.Lifetime.Err() != nil || !r.Unchanged() {
		return Status{}, false, cc.ErrUnavailable
	}
	job := &r.installer
	job.mu.Lock()
	if r.Executable() != "" {
		job.mu.Unlock()
		return Status{}, false, nil
	}
	if !job.running {
		job.progress.Store(0)
		job.running, job.failure = true, ""
		go func() {
			ctx, cancel := context.WithTimeout(r.Lifetime, 2*time.Minute)
			defer cancel()
			failure := r.install(ctx, a)
			job.mu.Lock()
			job.running, job.failure = false, failure
			job.mu.Unlock()
			if notify != nil && r.Lifetime.Err() == nil {
				notify()
			}
		}()
	}
	status := r.installStatusLocked()
	job.mu.Unlock()
	return status, true, nil
}

// Only this binary is passed to the runner. Its directory and all staging
// files remain outside the writable login home.
func (r *Runtime) binDir() (*os.Root, error) {
	parent, err := r.directory()
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err = parent.Mkdir("bin", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	st, err := parent.Lstat("bin")
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, cc.ErrUnavailable
	}
	return parent.OpenRoot("bin")
}

func (r *Runtime) InstalledProgram() string {
	dir, err := r.binDir()
	if err != nil {
		return ""
	}
	defer dir.Close()
	st, err := dir.Lstat(r.Binary)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0700 {
		return ""
	}
	return filepath.Join(dir.Name(), r.Binary)
}

func (r *Runtime) cleanInstalls() {
	dir, err := r.binDir()
	if err != nil {
		return
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".install-") {
			_ = dir.RemoveAll(e.Name())
		}
	}
}

func (r *Runtime) install(ctx context.Context, a Archive) string {
	const storage = "无法写入安装目录"
	dir, err := r.binDir()
	if err != nil {
		return storage
	}
	defer dir.Close()
	stage := ".install-" + auth.NewID()
	if err = dir.Mkdir(stage, 0700); err != nil {
		return storage
	}
	defer dir.RemoveAll(stage)
	temp, err := dir.OpenRoot(stage)
	if err != nil {
		return storage
	}
	defer temp.Close()
	file, err := temp.OpenFile("archive", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return storage
	}
	defer file.Close()
	if reason := r.download(ctx, a, file); reason != "" {
		return reason
	}
	out, err := temp.OpenFile("program", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return storage
	}
	err = extract(ctx, file, a, out)
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err != nil {
		return errArchive.Error()
	}
	if closeErr != nil || temp.Mkdir("check", 0700) != nil {
		return storage
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output := cliOutput{cancel: cancel}
	home := filepath.Join(temp.Name(), "check")
	code, err := r.Run(check, cc.CLIProcess{
		Program: filepath.Join(temp.Name(), "program"), Home: home, Argv: []string{"--version"},
		Env:    r.environment(home),
		Stdout: cliStream{&output, &output.stdout}, Stderr: io.Discard,
	})
	if err != nil || code != 0 || check.Err() != nil || !slices.Contains(strings.Fields(output.stdout.String()), r.Options.install.Version) {
		return "无法确认程序版本"
	}
	if err = r.Acquire(ctx); err != nil {
		return "安装已取消"
	}
	defer r.Release()
	if ctx.Err() != nil || !r.Unchanged() {
		return "安装已取消"
	}
	if r.Executable() != "" {
		return ""
	}
	if err = dir.Rename(stage+"/program", r.Binary); err != nil {
		return storage
	}
	r.until = time.Time{}
	return ""
}

func (r *Runtime) download(ctx context.Context, a Archive, file *os.File) string {
	const failure = "下载失败，请稍后重试"
	if r.installer.transport == nil {
		return failure
	}
	client := http.Client{Transport: r.installer.transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || !releaseURL(req.URL) {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil || !releaseURL(req.URL) {
		return failure
	}
	req.Header.Set("User-Agent", "Sprout")
	resp, err := client.Do(req)
	if err != nil {
		return failure
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxArchive {
		return failure
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, h, &r.installer), io.LimitReader(resp.Body, maxArchive+1))
	if err != nil || n > maxArchive {
		return failure
	}
	if n != a.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		return "安装包校验失败"
	}
	return ""
}

func (i *cliInstaller) Write(p []byte) (int, error) {
	i.progress.Add(int64(len(p)))
	return len(p), nil
}

func (r *Runtime) Inventory() setupdata.Program {
	// Observe the executable and the worker together. Otherwise a successful
	// rename between the two reads can look like a stopped, missing install.
	r.installer.mu.Lock()
	p := setupdata.Program{Connector: r.ID, Command: r.Binary, Installed: r.Executable() != ""}
	if spec := r.Options.install; spec != nil {
		a, ok := r.archive()
		item := &setupdata.Item{ID: "connector:" + p.Connector, Name: spec.Name, Source: "GitHub 官方发布", Version: spec.Version, Supported: ok, Bytes: a.Size}
		switch {
		case p.Installed:
			item.State = "installed"
		case !ok:
			item.State = "unsupported"
		default:
			status := r.installStatusLocked().Installation
			item.State, item.Reason = status.State, status.Error
		}
		item.Downloaded = r.installer.progress.Load()
		p.Install = item
	}
	r.installer.mu.Unlock()
	return p
}

func (r *Runtime) Installing() bool {
	r.installer.mu.Lock()
	defer r.installer.mu.Unlock()
	return r.installer.running
}
