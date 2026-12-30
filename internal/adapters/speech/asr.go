package speech

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"io"

	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	outbound "github.com/dearsprout/sprout/internal/shared/network"
)

const (
	ASRModel = "qwen3-asr-flash-realtime"

	DashScopeASR      = "dashscope-asr"
	OpenAIASR         = "openai-realtime"
	OpenAIASRModel    = "gpt-live-transcribe"
	TokenPlanASR      = "bailian-token-plan"
	TokenPlanASRModel = "qwen-audio-3.0-asr-flash"
)

var errASR = errors.New("transcription provider failed")
var asrModelID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._:/-]{0,127}$`)

type ASRConfig struct {
	URL      string         `json:"url"`
	APIKey   string         `json:"apiKey"`
	Model    string         `json:"model"`
	Protocol string         `json:"protocol,omitempty"`
	Network  outbound.Route `json:"-"`
}

func (c ASRConfig) Requested() bool {
	return c.URL != "" || c.APIKey != "" || c.Model != "" || c.Protocol != ""
}

type ASR struct {
	Report   func(error)
	endpoint string
	key      string
	model    string
	protocol string
	client   *http.Client
	batch    *providerClient
}

func NewASR(config ASRConfig) (*ASR, error) {
	if !config.Requested() {
		return nil, nil
	}
	protocol := config.Protocol
	if protocol == "" {
		protocol = DashScopeASR
	}
	var defaultURL, defaultModel string
	switch protocol {
	case DashScopeASR:
		defaultURL, defaultModel = "wss://dashscope.aliyuncs.com/api-ws/v1/realtime", ASRModel
	case OpenAIASR:
		defaultURL, defaultModel = "wss://api.openai.com/v1/realtime", OpenAIASRModel
	case TokenPlanASR:
		defaultURL, defaultModel = "https://token-plan.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation", TokenPlanASRModel
	default:
		return nil, errors.New("unsupported transcription protocol")
	}
	address, model := strings.TrimSpace(config.URL), strings.TrimSpace(config.Model)
	if address == "" {
		address = defaultURL
	}
	if model == "" {
		model = defaultModel
	}
	if !asrModelID.MatchString(model) {
		return nil, errors.New("invalid transcription model")
	}
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return nil, errors.New("invalid transcription URL")
	}
	ip, _ := netip.ParseAddr(endpoint.Hostname())
	secureScheme, localScheme := "wss", "ws"
	if protocol == TokenPlanASR {
		secureScheme, localScheme = "https", "http"
	}
	if endpoint.Scheme != secureScheme && !(endpoint.Scheme == localScheme && ip.IsLoopback()) {
		return nil, errors.New("transcription requires a TLS endpoint or loopback")
	}
	if strings.ContainsAny(config.APIKey, "\r\n") || strings.TrimSpace(config.APIKey) == "" && !ip.IsLoopback() {
		return nil, errors.New("transcription requires a provider API key")
	}
	query := endpoint.Query()
	switch protocol {
	case OpenAIASR:
		query.Del("model")
		query.Set("intent", "transcription")
	case DashScopeASR:
		query.Set("model", model)
	}
	endpoint.RawQuery = query.Encode()
	target := *endpoint
	if target.Scheme == "wss" {
		target.Scheme = "https"
	} else if target.Scheme == "ws" {
		target.Scheme = "http"
	}
	route := config.Network
	if route == nil {
		return nil, outbound.ErrBlocked
	}
	client := &http.Client{
		Transport:     route.EndpointTransport(&target),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	adapter := &ASR{endpoint: endpoint.String(), key: config.APIKey, model: model, protocol: protocol, client: client}
	if protocol == TokenPlanASR {
		adapter.batch = &providerClient{key: config.APIKey, http: client}
	}
	return adapter, nil
}

func (a *ASR) Streaming() bool { return a != nil && a.batch == nil }

func (a *ASR) Model() string {
	if a == nil {
		return ""
	}
	return a.model
}

type asrProviderEvent struct {
	Type       string `json:"type"`
	ItemID     string `json:"item_id"`
	Text       string `json:"text"`
	Stash      string `json:"stash"`
	Transcript string `json:"transcript"`
	Delta      string `json:"delta"`
}

type ASRStream struct {
	report func(error)
	conn   *websocket.Conn
	// Only the provider reader accesses the collected transcript.
	text      strings.Builder
	completed map[string]bool
	openAI    bool
	previous  int32
	hasSample bool
	started   bool
	turn      string
	pending   map[string]openAITranscript
}

func (a *ASR) Open(ctx context.Context, manual bool) (contract.ASRStream, error) {
	s, err := a.open(ctx, manual)
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (a *ASR) open(ctx context.Context, manual bool) (*ASRStream, error) {
	if !a.Streaming() {
		return nil, errASR
	}
	setup, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	headers := make(http.Header)
	if a.protocol == DashScopeASR {
		headers.Set("OpenAI-Beta", "realtime=v1")
	}
	if a.key != "" {
		headers.Set("Authorization", "Bearer "+a.key)
	}
	conn, response, err := websocket.Dial(setup, a.endpoint, &websocket.DialOptions{HTTPClient: a.client, HTTPHeader: headers})
	if err != nil {
		if response != nil && response.Body != nil {
			if a.Report != nil && response.StatusCode < 500 && response.StatusCode != 408 {
				body, _ := io.ReadAll(io.LimitReader(response.Body, 65536))
				if quota.Failure(body) {
					a.Report(quota.ErrExhausted)
				}
			}
			response.Body.Close()
		}
		return nil, errASR
	}
	conn.SetReadLimit(128 << 10)
	stream := &ASRStream{report: a.Report, conn: conn, completed: make(map[string]bool)}
	fail := func() (*ASRStream, error) { stream.Close(); return nil, errASR }
	if err := stream.wait(setup, "session.created"); err != nil {
		return fail()
	}
	if a.protocol == OpenAIASR {
		stream.openAI = true
		stream.pending = make(map[string]openAITranscript)
		if err := stream.configureOpenAI(setup, a.model); err != nil {
			return fail()
		}
		return stream, nil
	}
	var vad any
	if !manual {
		vad = map[string]any{"type": "server_vad", "threshold": 0.2, "silence_duration_ms": 600}
	}
	if err := stream.send(setup, map[string]any{"type": "session.update", "session": map[string]any{
		"modalities": []string{"text"}, "input_audio_format": "pcm", "sample_rate": 16000, "turn_detection": vad,
	}}); err != nil {
		return fail()
	}
	if err := stream.wait(setup, "session.updated"); err != nil {
		return fail()
	}
	return stream, nil
}

func (s *ASRStream) Close() { _ = s.conn.CloseNow() }

func (s *ASRStream) send(ctx context.Context, event any) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return errASR
	}
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.conn.Write(write, websocket.MessageText, raw); err != nil {
		return errASR
	}
	return nil
}

func (s *ASRStream) next(ctx context.Context) (asrProviderEvent, error) {
	kind, raw, err := s.conn.Read(ctx)
	var event asrProviderEvent
	if err != nil || kind != websocket.MessageText || json.Unmarshal(raw, &event) != nil || event.Type == "" ||
		event.Type == "error" || !s.openAI && event.Type == "conversation.item.input_audio_transcription.failed" {
		if s.report != nil && quota.Failure(raw) {
			s.report(quota.ErrExhausted)
		}
		return asrProviderEvent{}, errASR
	}
	if s.report != nil && event.Type == "conversation.item.input_audio_transcription.completed" {
		s.report(nil)
	}
	return event, nil
}

func (s *ASRStream) wait(ctx context.Context, want string) error {
	for {
		event, err := s.next(ctx)
		if err != nil {
			return err
		}
		if event.Type == want {
			return nil
		}
	}
}

func (s *ASRStream) Append(ctx context.Context, pcm []byte) error {
	if len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > contract.MaxASRChunk {
		return errASR
	}
	if s.openAI {
		pcm = s.resampleOpenAI(pcm)
		if len(pcm) == 0 {
			return nil
		}
	}
	return s.send(ctx, map[string]string{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(pcm)})
}

func (s *ASRStream) Finish(ctx context.Context) error {
	if s.openAI {
		if s.hasSample {
			tail := binary.LittleEndian.AppendUint16(nil, uint16(int16(s.previous)))
			if err := s.send(ctx, map[string]string{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(tail)}); err != nil {
				return err
			}
			s.hasSample = false
		}
		return s.send(ctx, map[string]string{"type": "input_audio_buffer.commit"})
	}
	return s.send(ctx, map[string]string{"type": "session.finish"})
}

func (s *ASRStream) Read(ctx context.Context) (contract.ASREvent, error) {
	if s.openAI {
		return s.readOpenAI(ctx)
	}
	const maxTranscript = 32 << 10
	for {
		event, err := s.next(ctx)
		if err != nil {
			return contract.ASREvent{}, err
		}
		switch event.Type {
		case "conversation.item.input_audio_transcription.text":
			if s.completed[event.ItemID] {
				continue
			}
			text := s.preview(event.Text + event.Stash)
			if len(text) > maxTranscript {
				return contract.ASREvent{}, errASR
			}
			return contract.ASREvent{Type: "partial", Text: text}, nil
		case "conversation.item.input_audio_transcription.completed":
			if s.completed[event.ItemID] {
				continue
			}
			if event.ItemID != "" {
				if len(s.completed) >= 128 {
					return contract.ASREvent{}, errASR
				}
				s.completed[event.ItemID] = true
			}
			text := strings.TrimSpace(event.Transcript)
			if text == "" {
				continue
			}
			if len(s.preview(text)) > maxTranscript {
				return contract.ASREvent{}, errASR
			}
			if s.text.Len() > 0 {
				s.text.WriteByte('\n')
			}
			s.text.WriteString(text)
			return contract.ASREvent{Type: "partial", Text: s.text.String()}, nil
		case "session.finished":
			return contract.ASREvent{Type: "final", Text: s.text.String()}, nil
		}
	}
}

func (s *ASRStream) preview(sentence string) string {
	if s.text.Len() == 0 {
		return sentence
	}
	if sentence == "" {
		return s.text.String()
	}
	return s.text.String() + "\n" + sentence
}

func (a *ASR) Transcribe(ctx context.Context, pcm []byte) (string, error) {
	if len(pcm) < 3200 || len(pcm)%2 != 0 || len(pcm) > contract.MaxInput {
		return "", errASR
	}
	if a.batch != nil {
		text, err := a.batch.transcribe(ctx, a.endpoint, a.model, pcm)
		if a.Report != nil {
			a.Report(err)
		}
		return text, err
	}
	stream, err := a.open(ctx, true)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	for len(pcm) > 0 {
		n := min(contract.MaxASRChunk, len(pcm))
		if err := stream.Append(ctx, pcm[:n]); err != nil {
			return "", err
		}
		pcm = pcm[n:]
	}
	if !stream.openAI {
		if err := stream.send(ctx, map[string]string{"type": "input_audio_buffer.commit"}); err != nil {
			return "", err
		}
	}
	if err := stream.Finish(ctx); err != nil {
		return "", err
	}
	for {
		event, err := stream.Read(ctx)
		if err != nil {
			return "", err
		}
		if event.Type == "final" {
			return event.Text, nil
		}
	}
}

func wave(pcm []byte) []byte { return pcmWave(pcm, 16000) }

func (c *providerClient) transcribe(ctx context.Context, endpoint, model string, pcm []byte) (string, error) {
	var out struct {
		Output struct {
			Text     string `json:"text"`
			Sentence struct {
				Text string `json:"text"`
			} `json:"sentence"`
		} `json:"output"`
	}
	e := c.postTo(ctx, endpoint, map[string]any{"model": model, "input": map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wave(pcm))}}}}}}, "parameters": map[string]any{"format": "wav", "sample_rate": 16000}}, &out)
	if e != nil {
		return "", e
	}
	text := strings.TrimSpace(out.Output.Text)
	if text == "" {
		text = strings.TrimSpace(out.Output.Sentence.Text)
	}
	if text == "" || len([]rune(text)) > 8000 {
		return "", errors.New("no usable speech transcript")
	}
	return text, nil
}
