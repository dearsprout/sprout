package speech

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/shared/procgroup"
)

type localServer struct {
	endpoint, key string
	client        *http.Client
	pid           int
	done          chan struct{}
	stop          sync.Once
}

var errStart = errors.New("本机听写程序启动失败，请重试")

func startServer(ctx context.Context, dir string) (*localServer, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errStart
	}
	address := listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	key := rand.Text()
	cmd := exec.Command(filepath.Join(dir, llamaVersion, "llama-server"), "-m", filepath.Join(dir, modelName), "--mmproj", filepath.Join(dir, projectorName), "--host", "127.0.0.1", "--port", port, "--no-webui", "-c", "2048", "-np", "1", "--temp", "0")
	procgroup.Isolate(cmd)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8", "LLAMA_API_KEY=" + key}
	listener.Close()
	if ctx.Err() != nil || cmd.Start() != nil {
		return nil, errStart
	}
	p := &localServer{endpoint: "http://" + address, key: key, pid: cmd.Process.Pid, done: make(chan struct{}),
		client: &http.Client{Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	go func() {
		_ = cmd.Wait()
		p.kill()
		close(p.done)
	}()
	setup, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-setup.Done():
			p.close()
			return nil, errStart
		case <-p.done:
			return nil, errStart
		case <-tick.C:
			if p.healthy(setup) {
				return p, nil
			}
		}
	}
}

func (p *localServer) kill()  { p.stop.Do(func() { procgroup.Kill(p.pid) }) }
func (p *localServer) close() { p.kill(); <-p.done }
func (p *localServer) healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint+"/health", nil)
	res, err := p.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var v struct{ Status string }
	return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&v) == nil && v.Status == "ok"
}

func (p *localServer) transcribe(ctx context.Context, pcm []byte, vocabulary string) (string, error) {
	input := map[string]any{"type": "input_audio", "input_audio": map[string]string{"data": base64.StdEncoding.EncodeToString(wave(pcm)), "format": "wav"}}
	body, err := json.Marshal(map[string]any{"temperature": 0, "messages": []any{
		map[string]any{"role": "system", "content": vocabulary},
		map[string]any{"role": "user", "content": []any{input}},
	}})
	if err != nil {
		return "", errASR
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", errASR
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return "", errASR
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errASR
	}
	var out struct {
		Choices []struct{ Message struct{ Content *string } }
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &out) != nil || len(out.Choices) != 1 || out.Choices[0].Message.Content == nil {
		return "", errASR
	}
	return transcript(*out.Choices[0].Message.Content), nil
}

var (
	languageTag = regexp.MustCompile(`(?i)^\s*language\s+[a-z-]+(?:\s*<asr_text>|\s*\n|\s*$)`)
	specialTag  = regexp.MustCompile(`<\|[^<>\r\n]{1,64}\|>|</?asr_text>`)
)

func transcript(s string) string {
	return strings.TrimSpace(specialTag.ReplaceAllString(languageTag.ReplaceAllString(s, ""), ""))
}
