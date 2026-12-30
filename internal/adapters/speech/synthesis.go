// Package speech adapts speech codecs; conversation reasoning remains in Sprout.
package speech

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
)

const MaxOutput = 24000 * 2 * 90

type SynthesisClient struct {
	providerClient
	endpoint, model, voice string
}

// NewSynthesis binds one explicit TTS endpoint and credential; it never derives them from chat.
func NewSynthesis(endpoint, key, model, voice string) (*SynthesisClient, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return nil, errors.New("invalid speech synthesis endpoint")
	}
	if strings.TrimSpace(model) == "" || strings.TrimSpace(voice) == "" || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("speech synthesis requires explicit model and voice")
	}
	return &SynthesisClient{endpoint: endpoint, model: model, voice: voice, providerClient: providerClient{key: key, http: &http.Client{Timeout: 75 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}}, nil
}
func (c *SynthesisClient) Available() bool { return c != nil && c.key != "" }

func pcmWave(pcm []byte, sampleRate uint32) []byte {
	b := make([]byte, 44+len(pcm))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+len(pcm)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], sampleRate)
	binary.LittleEndian.PutUint32(b[28:], 2*sampleRate)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(pcm)))
	copy(b[44:], pcm)
	return b
}
func (c *SynthesisClient) Synthesize(ctx context.Context, text string) ([]byte, error) {
	return c.synthesize(ctx, text, c.voice, "pcm")
}

var errSpeechFormat = errors.New("unsupported speech format")

// GenerateSpeech keeps encoded audio intact. Live playback still requests raw PCM.
func (c *SynthesisClient) GenerateSpeech(ctx context.Context, text, voice string) ([]byte, error) {
	if voice == "" {
		voice = c.voice
	}
	body, err := c.synthesize(ctx, text, voice, "mp3")
	if !errors.Is(err, errSpeechFormat) {
		return body, err
	}
	pcm, err := c.synthesize(ctx, text, voice, "pcm")
	if err != nil {
		return nil, err
	}
	return pcmWave(pcm, 24000), nil
}

func (c *SynthesisClient) synthesize(ctx context.Context, text, voice, format string) ([]byte, error) {
	if strings.TrimSpace(text) == "" || len([]rune(text)) > 400 {
		return nil, errors.New("invalid speech text length")
	}
	var out struct {
		Output struct {
			Audio struct {
				URL string `json:"url"`
			} `json:"audio"`
		} `json:"output"`
	}
	e := c.postTo(ctx, c.endpoint, map[string]any{"model": c.model, "input": map[string]any{"text": text, "voice": voice, "format": format, "sample_rate": 24000}}, &out)
	if e != nil {
		return nil, e
	}
	u, e := url.Parse(out.Output.Audio.URL)
	// Token Plan can return an HTTP OSS link. Upgrade this known bucket to TLS;
	// never fetch plaintext audio or follow a downgrade redirect.
	if e == nil && u.Scheme == "http" && u.Host == "dashscope-result-bj.oss-cn-beijing.aliyuncs.com" {
		u.Scheme = "https"
	}
	// Only the provider's signed object-storage CDN, never model keys on downloads.
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.HasSuffix(u.Hostname(), ".aliyuncs.com") {
		return nil, errors.New("invalid speech audio location")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, e
	}
	res, e := c.http.Do(req)
	if e != nil {
		return nil, errors.New("speech audio download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("speech audio HTTP %d", res.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, MaxOutput+1))
	if e != nil || len(body) == 0 || len(body) > MaxOutput {
		return nil, errors.New("invalid speech audio size")
	}
	if kind, _ := media.InspectAudio(body); kind != "" {
		if format == "pcm" {
			return nil, errors.New("expected raw speech audio")
		}
		return body, nil
	}
	mime, _, _ := strings.Cut(strings.ToLower(res.Header.Get("Content-Type")), ";")
	if len(body)%2 != 0 || strings.HasPrefix(mime, "text/") || mime == "application/json" {
		return nil, errors.New("invalid speech PCM")
	}
	if format == "pcm" {
		return body, nil
	}
	if mime == "audio/pcm" || mime == "audio/x-pcm" || strings.HasSuffix(strings.ToLower(u.Path), ".pcm") {
		return pcmWave(body, 24000), nil
	}
	return nil, errors.New("unknown speech audio format")
}
