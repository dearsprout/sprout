package services

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

//go:embed ncmcli/bridge.cjs
var musicBridge []byte

const musicCLIHash = "0d586c070cbe90a60132056a42ae8fd565b73294353faf4842cd10f9e634bb88"

type MusicCLI struct {
	Dir    string
	Client *http.Client
	Screen func(context.Context, string, map[string]string) error
}

func (m MusicCLI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const base = "https://openncm.music.163.com"
	fail := func() { w.WriteHeader(503) }
	if m.Client.Transport == nil || r.Method != "POST" && r.Method != "GET" || r.URL.IsAbs() || r.URL.Host != "" || strings.Contains(strings.ToLower(r.URL.Path), "report") || m.Screen != nil && m.Screen(r.Context(), base, nil) != nil {
		fail()
		return
	}
	req := r.Clone(r.Context())
	req.URL.Scheme = "https"
	req.URL.Host = "openncm.music.163.com"
	req.Host = req.URL.Host
	req.RequestURI = ""
	req.Header.Del("Connection")
	req.Header.Del("Proxy-Authorization")
	req.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	req.Close = true
	resp, e := m.Client.Do(req)
	if e != nil {
		fail()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		fail()
		return
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if e != nil || len(b) > 2<<20 {
		fail()
		return
	}
	for _, k := range []string{"Content-Type", "Content-Encoding"} {
		if value := resp.Header.Get(k); value != "" {
			w.Header().Set(k, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(b)
}

var musicLink = regexp.MustCompile("https://[A-Za-z0-9.-]+/[^\\s\\x22'<>]+")

// The CLI also treats privateKey as a filename. Never pass an unchecked
// string here, even when the CLI runs with an isolated HOME.
func musicPrivateKey(raw string) (string, error) {
	var der []byte
	if strings.HasPrefix(raw, "-----BEGIN ") {
		block, rest := pem.Decode([]byte(raw))
		if block == nil || len(bytes.TrimSpace(rest)) > 0 || block.Type != "PRIVATE KEY" && block.Type != "RSA PRIVATE KEY" {
			return "", cc.ErrCredentialRejected
		}
		der = block.Bytes
	} else {
		var e error
		der, e = base64.StdEncoding.DecodeString(strings.Join(strings.Fields(raw), ""))
		if e != nil {
			return "", cc.ErrCredentialRejected
		}
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		key, err = x509.ParsePKCS1PrivateKey(der)
	}
	if _, ok := key.(*rsa.PrivateKey); err != nil || !ok {
		return "", cc.ErrCredentialRejected
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", cc.ErrCredentialRejected
	}
	return base64.StdEncoding.EncodeToString(encoded), nil
}

func musicCommandAvailable(help []byte, args []string) bool {
	// Dynamic subcommands are resolved by the platform for each application.
	// The top-level usage page can also be returned for unknown commands.
	line, _, _ := strings.Cut(string(help), "\n")
	usage := strings.Fields(line)
	if len(usage) < 4 || usage[0] != "Usage:" || usage[1] != "ncm-cli" || !slices.Equal(usage[2:4], args[:2]) {
		return false
	}
	fields := strings.Fields(string(help))
	for i := 2; i < len(args); i += 2 {
		if !slices.Contains(fields, args[i]) {
			return false
		}
	}
	return true
}

// PATH may point at a version manager that installs Node under HOME. Resolve
// once per operation using the service's HOME, before creating the CLI sandbox.
func resolveMusicNode(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-p", "process.execPath")
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH")}
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	node := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(node) || strings.ContainsAny(node, "\r\n") {
		return "", cc.ErrMusicRuntime
	}
	if info, err := os.Stat(node); err != nil || !info.Mode().IsRegular() {
		return "", cc.ErrMusicRuntime
	}
	if _, err := exec.LookPath(node); err != nil {
		return "", cc.ErrMusicRuntime
	}
	return node, nil
}

func (m MusicCLI) Program() string {
	cli := filepath.Join(m.Dir, "node_modules", "@music163", "ncm-cli", "dist", "index.js")
	if info, err := os.Lstat(cli); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	if data, err := os.ReadFile(cli); err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != musicCLIHash {
		return ""
	}
	return cli
}

func (m MusicCLI) Run(ctx context.Context, v *auth.Credential, args []string, notify func(string, string)) ([]byte, error) {
	key, err := musicPrivateKey(v.Secret)
	if err != nil {
		return nil, err
	}
	v.Secret = key
	cli := m.Program()
	if cli == "" {
		return nil, cc.ErrProviderUnreachable
	}
	node, e := resolveMusicNode(ctx)
	if e != nil {
		return nil, e
	}
	home, e := os.MkdirTemp("", "sprout-ncm-")
	if e != nil {
		return nil, cc.ErrUnavailable
	}
	defer os.RemoveAll(home)
	config := filepath.Join(home, ".config", "ncm-cli")
	if os.MkdirAll(config, 0700) != nil || os.WriteFile(filepath.Join(home, "bridge.cjs"), musicBridge, 0600) != nil {
		return nil, cc.ErrUnavailable
	}
	for name, b := range v.Session {
		if !musicSessionFile(name) || os.WriteFile(filepath.Join(home, name), b, 0600) != nil {
			return nil, cc.ErrUnavailable
		}
	}
	socket, e := net.Listen("unix", filepath.Join(home, "api.sock"))
	if e != nil {
		return nil, cc.ErrUnavailable
	}
	server := &http.Server{Handler: m, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 22 * time.Second}
	go server.Serve(socket)
	defer server.Close()
	run := func(argv ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, node, "--require", filepath.Join(home, "bridge.cjs"), cli)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "NO_COLOR=1"}
		stdin, _ := json.Marshal(argv)
		cmd.Stdin = bytes.NewReader(stdin)
		pipe, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return nil, cc.ErrProviderUnreachable
		}
		var out bytes.Buffer
		scanner := bufio.NewScanner(pipe)
		scanner.Buffer(nil, 2<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if out.Len()+len(line) > 2<<20 {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return nil, cc.ErrResponseWithheld
			}
			if notify != nil && argv[0] == "login" {
				if link := musicLink.FindString(line); (strings.HasPrefix(line, "SPROUT_QR ") || strings.Contains(strings.ToLower(line), "qr") || strings.Contains(line, "登录链接") || strings.Contains(line, "扫码")) && ValidSignInURL(link, *v) {
					notify("pending", link)
				}
				if strings.Contains(line, "已扫码") || strings.Contains(line, "已扫描") || strings.Contains(line, "等待确认") {
					notify("scanned", "")
				}
				if strings.HasPrefix(line, "SPROUT_QR ") {
					continue
				}
			}
			out.WriteString(line)
			out.WriteByte('\n')
		}
		if scanner.Err() != nil {
			_ = cmd.Process.Kill()
		}
		err = cmd.Wait()
		if scanner.Err() != nil || ctx.Err() != nil {
			return nil, cc.ErrProviderUnreachable
		}
		text := out.String()
		var envelope struct {
			Success *bool
			Message string
		}
		_ = json.Unmarshal(out.Bytes(), &envelope)
		if len(argv) > 0 && argv[len(argv)-1] == "--help" && err == nil {
			return out.Bytes(), nil
		}
		if err != nil || envelope.Success != nil && !*envelope.Success || strings.Contains(text, "[错误]") || strings.HasPrefix(text, "Usage:") {
			switch {
			case strings.Contains(text, "签名") || strings.Contains(text, "私钥") || strings.Contains(text, "应用不存在") || strings.Contains(text, "appId") || strings.Contains(text, "API key"):
				return nil, cc.ErrCredentialRejected
			case strings.Contains(text, "未登录") || strings.Contains(text, "请先登录") || strings.Contains(text, "登录过期"):
				return nil, cc.ErrConnect
			case strings.Contains(text, "请求总量超限"):
				return nil, cc.ErrRateLimit
			case strings.Contains(text, "unknown command") || strings.HasPrefix(text, "Usage:"):
				return nil, fmt.Errorf("%w: 网易云音乐当前没有开放这项命令", cc.ErrInvalidInvocation)
			}
			return nil, cc.ErrProviderUnreachable
		}
		return bytes.TrimSpace(out.Bytes()), nil
	}
	if len(v.Session) == 0 {
		for _, pair := range [][2]string{{"appId", v.AppID}, {"privateKey", v.Secret}} {
			if _, e := run("config", "set", pair[0], pair[1]); e != nil {
				return nil, e
			}
		}
	}
	if len(args) > 2 {
		help, err := run(args[0], args[1], "--help")
		if err != nil {
			return nil, err
		}
		if !musicCommandAvailable(help, args) {
			return nil, fmt.Errorf("%w: 网易云音乐没有为当前应用开放这项命令", cc.ErrInvalidInvocation)
		}
	}
	raw, e := run(args...)
	if e != nil {
		return nil, e
	}
	if args[0] == "login" {
		check, e := run("login", "--check")
		var status struct{ Success bool }
		if e != nil || json.Unmarshal(check, &status) != nil || !status.Success {
			return nil, cc.ErrProviderUnreachable
		}
		raw = nil
	} else {
		if args[0] == "playlist" && (args[1] == "delete" || args[1] == "add" || args[1] == "remove" || args[1] == "create") || args[0] == "song" && (args[1] == "like" || args[1] == "dislike") {
			var receipt struct{ Success bool }
			if json.Unmarshal(raw, &receipt) != nil || !receipt.Success {
				return nil, cc.ErrInvocationUnknown
			}
		}
		if !json.Valid(raw) {
			return nil, cc.ErrProviderUnreachable
		}
		if echo, e := guard.ContainsSecret(raw, v.Secret); e != nil || echo {
			return nil, cc.ErrResponseWithheld
		}
	}
	files := map[string][]byte{}
	remaining := int64(1 << 20)
	e = filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(home, path)
		if !d.Type().IsRegular() || !musicSessionFile(name) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > remaining {
			return cc.ErrUnavailable
		}
		remaining -= info.Size()
		b, err := os.ReadFile(path)
		if err == nil {
			files[name] = b
		}
		return err
	})
	if e != nil || len(files) == 0 {
		return nil, cc.ErrUnavailable
	}
	v.Session = files
	return raw, nil
}

func musicSessionFile(path string) bool {
	return path == ".netease_mcp_device.json" || filepath.Dir(path) == ".config/ncm-cli" && filepath.Ext(path) == ".json" && !strings.Contains(filepath.Base(path), ".log")
}
