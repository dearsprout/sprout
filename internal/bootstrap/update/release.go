package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	updates "github.com/dearsprout/sprout/internal/features/updates/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
	"golang.org/x/mod/semver"
)

type Asset struct {
	File   string `json:"file"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Manifest struct {
	AuthDefault     string           `json:"authDefault,omitempty"`
	Version         string           `json:"version"`
	Schema          int              `json:"schema"`
	ConfigVersion   int              `json:"configVersion"`
	ReleaseNotesURL string           `json:"releaseNotesUrl"`
	Platforms       map[string]Asset `json:"platforms"`
}

func failure(err error) *updates.UpdateProblem {
	var p *updates.UpdateProblem
	if errors.As(err, &p) {
		return p
	}
	return releaseinfo.Problem("update_failed", "升级未完成，请检查本机服务和磁盘空间。")
}
func validVersion(s string) bool {
	core, _, _ := strings.Cut(s, "-")
	core, _, _ = strings.Cut(core, "+")
	return len(s) <= 100 && strings.Count(core, ".") == 2 && semver.IsValid("v"+s)
}
func ReleaseBase(value string) string {
	if value == "" {
		value = os.Getenv("SPROUT_RELEASE_URL")
	}
	if value == "" {
		value = releaseinfo.ReleaseURL
	}
	return strings.TrimRight(value, "/")
}
func releaseDirectory(base, version string) string {
	if version == "" {
		return base
	}
	if prefix, ok := strings.CutSuffix(base, "/releases/latest/download"); ok {
		return prefix + "/releases/download/v" + version
	}
	return base + "/" + version
}
func releaseRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	prev := via[len(via)-1].URL
	local := releaseinfo.Loopback(u)
	if len(via) > 5 || u.User != nil || u.Opaque != "" || local != releaseinfo.Loopback(prev) {
		return http.ErrUseLastResponse
	}
	if u.Scheme != "https" && !(local && prev.Scheme == "http" && u.Scheme == "http") {
		return http.ErrUseLastResponse
	}
	if !local && !network.ValidHost(u.Hostname()) {
		return http.ErrUseLastResponse
	}
	// Signed download URLs may contain a query. Never forward it as a Referer.
	req.Header = http.Header{"User-Agent": {""}}
	return nil
}

func (cfg Options) fetch(ctx context.Context, raw string) (io.ReadCloser, error) {
	u, err := releaseinfo.Address(raw)
	if err != nil {
		return nil, err
	}
	transport := cfg.Route.InstallTransport()
	if releaseinfo.Loopback(u) {
		transport = &http.Transport{DisableKeepAlives: true, DisableCompression: true}
	}
	client := http.Client{Transport: transport, CheckRedirect: releaseRedirect}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, releaseinfo.Problem("release_url_invalid", "发布地址无效。")
	}
	req.Header.Set("User-Agent", "")
	resp, err := client.Do(req)
	if err == nil {
		if resp.StatusCode == http.StatusOK {
			return resp.Body, nil
		}
		resp.Body.Close()
	}
	return nil, releaseinfo.Problem("update_fetch_failed", "无法下载发布文件，请检查发布地址和网络。")
}
func (m Manifest) asset() Asset { return m.Platforms[runtime.GOOS+"-"+runtime.GOARCH] }
func (m Manifest) validate(version string) error {
	invalid := releaseinfo.Problem("update_invalid_manifest", "发布清单无效或版本不匹配。")
	if !validVersion(m.Version) || version != "" && version != m.Version || m.Schema <= 0 || m.ConfigVersion <= 0 {
		return invalid
	}
	if m.ReleaseNotesURL != "" {
		if _, err := releaseinfo.Address(m.ReleaseNotesURL); err != nil {
			return invalid
		}
	}
	a := m.asset()
	if a.File == "" {
		return releaseinfo.Problem("update_unsupported", "此版本不支持当前平台。")
	}
	digest, err := hex.DecodeString(a.SHA256)
	if err != nil || len(digest) != 32 || a.Size <= 0 || a.Size > 2<<30 || a.File != filepath.Base(a.File) || strings.ContainsAny(a.File, "?#%\\:") || a.File == "." || a.File == ".." {
		return invalid
	}
	info := releaseinfo.BuildInfo()
	if m.Schema < info.Schema || m.ConfigVersion < info.ConfigVersion || validVersion(info.Version) && semver.Compare("v"+m.Version, "v"+info.Version) < 0 {
		return releaseinfo.Problem("update_downgrade", "不能降级程序、数据库或配置。")
	}
	return nil
}
func (cfg Options) readRelease(ctx context.Context, base, version string) (Manifest, error) {
	var m Manifest
	if _, err := releaseinfo.Address(base); err != nil {
		return m, err
	}
	if version != "" && !validVersion(version) {
		return m, releaseinfo.Problem("invalid_params", "请输入完整的语义化版本号。")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	body, err := cfg.fetch(ctx, releaseDirectory(base, version)+"/manifest.json")
	if err != nil {
		return m, err
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &m) != nil {
		return m, releaseinfo.Problem("update_invalid_manifest", "发布清单无效。")
	}
	return m, m.validate(version)
}

func (cfg Options) download(ctx context.Context, s *Record) (string, error) {
	a := s.Release.asset()
	bad := func(message string) error {
		return releaseinfo.Problem("update_verification_failed", message)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	body, err := cfg.fetch(ctx, releaseDirectory(s.Source, s.Release.Version)+"/"+a.File)
	if err != nil {
		return "", err
	}
	defer body.Close()
	dir := cfg.CacheDir()
	if dir == "" {
		dir = filepath.Join(cfg.CacheRoot, "updates")
	}
	if err = service.EnsureHome(dir); err != nil {
		return "", err
	}
	s.Download = filepath.Join(dir, ".sprout-download-"+s.OperationID)
	if err := s.Save(cfg.Home); err != nil {
		return "", err
	}
	f, err := os.OpenFile(s.Download, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		f.Close()
		if !keep {
			os.Remove(f.Name())
		}
	}()
	hash := sha256.New()
	reader := io.LimitReader(body, a.Size+1)
	var total int64
	lastReport := time.Now()
	cfg.report(fmt.Sprintf("下载中 0 / %d 字节", a.Size))
	buf := make([]byte, 128<<10)
	for {
		n, e := reader.Read(buf)
		if n > 0 {
			if _, err = f.Write(buf[:n]); err != nil {
				return "", err
			}
			hash.Write(buf[:n])
			total += int64(n)
			if total == a.Size || time.Since(lastReport) >= 3*time.Second {
				cfg.report(fmt.Sprintf("下载中 %d / %d 字节", total, a.Size))
				lastReport = time.Now()
			}
			if pct := int(total * 80 / a.Size); pct >= s.Progress+4 {
				s.Progress = pct
				if err = s.Save(cfg.Home); err != nil {
					return "", err
				}
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", releaseinfo.Problem("update_download_failed", "升级文件下载中断，请检查网络后重试。")
		}
	}
	cfg.report("校验文件大小、SHA-256 和版本…")
	if total != a.Size {
		return "", bad(fmt.Sprintf("升级文件大小不符，预期 %d 字节，已读取 %d 字节。请重新下载。", a.Size, total))
	}
	if !strings.EqualFold(fmt.Sprintf("%x", hash.Sum(nil)), a.SHA256) {
		return "", bad("升级文件的 SHA-256 校验值不符，请检查下载源后重试。")
	}
	if err = errors.Join(f.Chmod(0700), f.Sync(), f.Close()); err != nil {
		return "", err
	}
	var b control.BuildInformation
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, f.Name(), "version", "--json").Output()
	switch {
	case probe.Err() != nil:
		return "", bad("读取升级程序版本超时，请稍后重试。")
	case errors.Is(err, os.ErrPermission):
		return "", bad("无法执行升级程序，请检查缓存目录的执行权限和挂载选项。")
	case err != nil:
		return "", bad("升级程序未能运行，请检查系统平台和运行环境。")
	case json.Unmarshal(out, &b) != nil:
		return "", bad("无法解析升级程序返回的版本信息。")
	case b.Version != s.Release.Version:
		return "", bad("升级程序版本与发布清单不一致。")
	case b.Schema != s.Release.Schema || b.ConfigVersion != s.Release.ConfigVersion:
		return "", bad("升级程序的数据库或配置版本与发布清单不一致。")
	}
	keep = true
	return f.Name(), nil
}
