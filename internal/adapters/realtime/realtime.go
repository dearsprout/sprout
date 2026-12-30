package realtime

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	outbound "github.com/dearsprout/sprout/internal/shared/network"
	"golang.org/x/sync/errgroup"
)

var errProvider = errors.New("realtime audio provider unavailable")

const setupTimeout = 12 * time.Second

const DashScopeOmni = "dashscope-omni"
const TokenPlanAudio = "bailian-token-plan"
const TokenPlanCallModel = "qwen-audio-3.0-realtime-plus"

const DefaultBargeInMS = 500
const DefaultTranscriptWaitMS = 3000

type RealtimeConfig struct {
	// Transcribe uses the speech role pinned to this call, on 16 kHz mono PCM16.
	Transcribe func(context.Context, []byte) (string, error) `json:"-"`

	TurnDetection           TurnDetectionConfig `json:"turnDetection"`
	BargeInMS               int                 `json:"bargeInMs,omitempty"`
	TranscriptWaitMS        int                 `json:"transcriptWaitMs,omitempty"`
	InputTranscriptionModel string              `json:"inputTranscriptionModel,omitempty"`
	Protocol                string              `json:"protocol,omitempty"`
	Network                 outbound.Route      `json:"-"`
	URL                     string              `json:"url"`
	Model                   string              `json:"model"`
	APIKey                  string              `json:"apiKey"`
	Voice                   string              `json:"voice"`
	SupportedVoices         []string            `json:"supportedVoices"`
}

// RealtimeProvider adapts a configured duplex audio WebSocket.
type RealtimeProvider struct {
	synthesize              func(context.Context, string) ([]byte, error)
	Report                  func(error)
	transcribe              func(context.Context, []byte) (string, error)
	holdTranscriber         func() func()
	turnDetection           *turnDetection
	bargeIn                 time.Duration
	transcriptWait          time.Duration
	inputTranscriptionModel string
	endpoint                string
	protocol                string
	modelID                 string
	key                     string
	voice                   string
	voices                  []string
	client                  *http.Client
}

func NewRealtimeProvider(config RealtimeConfig) (*RealtimeProvider, error) {
	if strings.TrimSpace(config.URL) == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(strings.TrimSpace(config.URL))
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return nil, errors.New("invalid realtime provider URL")
	}
	ip, _ := netip.ParseAddr(endpoint.Hostname())
	loopback := ip.IsLoopback()
	if endpoint.Scheme != "wss" && (endpoint.Scheme != "ws" || !loopback) {
		return nil, errors.New("realtime provider requires WSS or a loopback WS address")
	}
	model := strings.TrimSpace(config.Model)
	if model == "" || !validEventID(model) {
		return nil, errors.New("realtime audio requires a model ID")
	}
	if strings.ContainsAny(config.APIKey, "\r\n") || (strings.TrimSpace(config.APIKey) == "" && !loopback) {
		return nil, errors.New("realtime audio requires a provider API key")
	}
	if config.Protocol != "" && config.Protocol != "openai-realtime" && config.Protocol != DashScopeOmni && config.Protocol != TokenPlanAudio {
		return nil, errors.New("unsupported realtime audio protocol")
	}
	if config.BargeInMS == 0 {
		config.BargeInMS = DefaultBargeInMS
	}
	if config.BargeInMS < 100 || config.BargeInMS > 2000 {
		return nil, errors.New("invalid barge-in duration")
	}
	if config.TranscriptWaitMS == 0 {
		config.TranscriptWaitMS = DefaultTranscriptWaitMS
	}
	if config.TranscriptWaitMS < 1 || config.TranscriptWaitMS > 30000 {
		return nil, errors.New("invalid transcript wait")
	}
	detection, err := config.TurnDetection.resolve(config.Protocol, model)
	if err != nil {
		return nil, err
	}
	voice := strings.TrimSpace(config.Voice)
	if config.Protocol == TokenPlanAudio && voice == "" {
		voice = "longanqian"
	}
	if config.Protocol == TokenPlanAudio && config.SupportedVoices == nil {
		config.SupportedVoices = []string{voice}
	}
	if config.Protocol == DashScopeOmni {
		if voice == "" {
			voice = "Tina"
		}
		if config.SupportedVoices == nil {
			config.SupportedVoices = []string{"Tina", "longanlingxin", voice}
		}
	}
	for _, id := range config.SupportedVoices {
		if id == "" || !validEventID(id) {
			return nil, errors.New("invalid configured realtime voice ID")
		}
	}
	if voice != "" && !acceptsVoice(config.SupportedVoices, voice) {
		return nil, errors.New("unsupported realtime voice ID")
	}
	query := endpoint.Query()
	query.Set("model", model)
	endpoint.RawQuery = query.Encode()
	route := config.Network
	if route == nil {
		return nil, outbound.ErrBlocked
	}
	address := *endpoint
	if address.Scheme == "wss" {
		address.Scheme = "https"
	} else {
		address.Scheme = "http"
	}
	transport := route.EndpointTransport(&address)
	if address.Scheme == "https" {
		// Tickets are private to this provider and expire with its configuration.
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.ClientSessionCache = tls.NewLRUClientSessionCache(8)
	}
	return &RealtimeProvider{
		transcribe:              config.Transcribe,
		turnDetection:           detection,
		bargeIn:                 time.Duration(config.BargeInMS) * time.Millisecond,
		transcriptWait:          time.Duration(config.TranscriptWaitMS) * time.Millisecond,
		inputTranscriptionModel: config.InputTranscriptionModel, protocol: config.Protocol, endpoint: endpoint.String(), modelID: model, key: config.APIKey, voice: voice, voices: slices.Clone(config.SupportedVoices),
		client: &http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// WithTranscriber pins the speech route when the call starts.
func (p RealtimeProvider) WithTranscriber(fn func(context.Context, []byte) (string, error), hold func() func()) *RealtimeProvider {
	p.transcribe, p.holdTranscriber = fn, hold
	return &p
}

func (p *RealtimeProvider) SupportsVoice(id string) bool {
	return acceptsVoice(p.voices, id)
}

func (p *RealtimeProvider) usesQwenAudioWire() bool {
	return p.protocol == DashScopeOmni || p.protocol == TokenPlanAudio
}

func acceptsVoice(configured []string, id string) bool {
	if configured != nil {
		return slices.Contains(configured, id)
	}
	return supportedVoice(id)
}

func supportedVoice(id string) bool {
	switch id {
	case "alloy", "ash", "ballad", "cedar", "coral", "echo", "marin", "sage", "shimmer", "verse":
		return true
	default:
		return false
	}
}

type audioFormat struct {
	Type string `json:"type"`
	Rate int    `json:"rate"`
}

type audioInput struct {
	Transcription map[string]string `json:"transcription,omitempty"`
	Format        audioFormat       `json:"format"`
	TurnDetection *turnDetection    `json:"turn_detection"`
}

type audioOutput struct {
	Format audioFormat `json:"format"`
	Voice  string      `json:"voice,omitempty"`
}

type audioSettings struct {
	Input  audioInput  `json:"input"`
	Output audioOutput `json:"output"`
}

type realtimeSession struct {
	Tools            []map[string]any `json:"tools,omitempty"`
	Type             string           `json:"type"`
	Instructions     string           `json:"instructions,omitempty"`
	OutputModalities []string         `json:"output_modalities,omitempty"`
	Audio            audioSettings    `json:"audio"`
}

var errPrepare = errors.New("voice context unavailable")

// Only dial and receive the provider greeting in parallel. Session data stays
// local until Prepare has checked the session and persisted the opening snapshot.
func (p *RealtimeProvider) open(ctx context.Context, mode contract.Mode, preferred, callID string, prepare func(context.Context) (contract.Context, error)) (*websocket.Conn, string, error) {
	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	group, setup := errgroup.WithContext(ctx)
	var conn *websocket.Conn
	var snapshot contract.Context
	if prepare != nil {
		group.Go(func() error {
			start := time.Now()
			var err error
			snapshot, err = prepare(setup)
			slog.Info("voice prepare", "call_id", callID, "duration_ms", elapsedMS(start), "ok", err == nil)
			if err != nil {
				return errPrepare
			}
			return nil
		})
	}
	group.Go(func() error {
		var err error
		conn, err = p.dial(setup, callID)
		if err != nil {
			return err
		}
		if p.usesQwenAudioWire() {
			start := time.Now()
			err = readSession(setup, conn, "session.created", nil)
			slog.Info("voice session.created", "call_id", callID, "duration_ms", elapsedMS(start), "ok", err == nil)
		}
		return err
	})
	err := group.Wait()
	if err == nil {
		var voice string
		if p.usesQwenAudioWire() {
			voice, err = p.configureOmni(ctx, conn, mode, preferred, callID, snapshot.Instructions, snapshot.Tools...)
		} else {
			voice, err = p.configureRealtime(ctx, conn, mode, preferred, callID, snapshot.Instructions, snapshot.Tools...)
		}
		if err == nil {
			return conn, voice, nil
		}
	}
	if conn != nil {
		_ = conn.CloseNow()
	}
	return nil, "", err
}

func elapsedMS(start time.Time) float64 { return float64(time.Since(start).Microseconds()) / 1000 }

func (p *RealtimeProvider) dial(ctx context.Context, callID string) (*websocket.Conn, error) {
	options := &websocket.DialOptions{HTTPClient: p.client, HTTPHeader: make(http.Header)}
	if p.key != "" {
		options.HTTPHeader.Set("Authorization", "Bearer "+p.key)
	}
	// Get the whole configured route (including DNS/proxy) before TLS, then
	// separate the TLS handshake and HTTP upgrade. Hooks can outlive a timeout.
	start := time.Now()
	var mu sync.Mutex
	var tlsStart, connected time.Time
	var resumed bool
	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() { mu.Lock(); tlsStart = time.Now(); mu.Unlock() },
		TLSHandshakeDone:  func(state tls.ConnectionState, _ error) { mu.Lock(); resumed = state.DidResume; mu.Unlock() },
		GotConn:           func(httptrace.GotConnInfo) { mu.Lock(); connected = time.Now(); mu.Unlock() },
	}
	conn, response, err := websocket.Dial(httptrace.WithClientTrace(ctx, trace), p.endpoint, options)
	mu.Lock()
	end := time.Now()
	if connected.IsZero() {
		connected = end
	}
	if tlsStart.IsZero() {
		tlsStart = connected
	}
	routeMS, tlsMS, upgradeMS, didResume := intervalMS(start, tlsStart), intervalMS(tlsStart, connected), intervalMS(connected, end), resumed
	mu.Unlock()
	slog.Info("voice upstream dial", "call_id", callID, "duration_ms", intervalMS(start, end), "route_ms", routeMS,
		"tls_ms", tlsMS, "tls_resumed", didResume, "upgrade_ms", upgradeMS, "ok", err == nil)
	if err != nil {
		if response != nil && response.Body != nil {
			if p.Report != nil && response.StatusCode < 500 && response.StatusCode != 408 {
				body, _ := io.ReadAll(io.LimitReader(response.Body, 65536))
				if quota.Failure(body) {
					p.Report(quota.ErrExhausted)
				}
			}
			response.Body.Close()
		}
		return nil, errProvider
	}
	conn.SetReadLimit(providerFrameLimit)
	return conn, nil
}

func intervalMS(from, to time.Time) float64 { return float64(to.Sub(from).Microseconds()) / 1000 }

func readSession(ctx context.Context, conn *websocket.Conn, want string, target any) error {
	for {
		kind, raw, err := conn.Read(ctx)
		var reply struct {
			Type    string          `json:"type"`
			Session json.RawMessage `json:"session"`
		}
		if err != nil || kind != websocket.MessageText || json.Unmarshal(raw, &reply) != nil || reply.Type == "" || reply.Type == "error" {
			return errProvider
		}
		if reply.Type != want {
			continue
		}
		if target != nil && json.Unmarshal(reply.Session, target) != nil {
			return errProvider
		}
		return nil
	}
}

func updateSession(ctx context.Context, conn *websocket.Conn, callID string, request, target any) error {
	start := time.Now()
	err := writeFrame(ctx, conn, request)
	sent := time.Now()
	if err == nil {
		err = readSession(ctx, conn, "session.updated", target)
	}
	slog.Info("voice session.update", "call_id", callID, "duration_ms", elapsedMS(start), "send_ms", intervalMS(start, sent), "ack_ms", elapsedMS(sent), "ok", err == nil)
	if err != nil {
		return errProvider
	}
	return nil
}

func (p *RealtimeProvider) checkInitialDetection(callID string, mode contract.Mode, got *turnDetection) bool {
	start := time.Now()
	ok := p.verifyDetection(mode, got)
	slog.Info("voice turn detection", "call_id", callID, "duration_ms", elapsedMS(start), "ok", ok)
	return ok
}

func (p *RealtimeProvider) configureRealtime(ctx context.Context, conn *websocket.Conn, mode contract.Mode, preferred, callID, instructions string, tools ...contract.Tool) (string, error) {
	pcm := audioFormat{Type: "audio/pcm", Rate: SampleRate}
	input := audioInput{Format: pcm, TurnDetection: p.detection(mode)}
	if p.inputTranscriptionModel != "" {
		input.Transcription = map[string]string{"model": p.inputTranscriptionModel}
	}
	voice := p.voice
	if p.SupportsVoice(preferred) {
		voice = preferred
	}
	request := struct {
		Type    string          `json:"type"`
		Session realtimeSession `json:"session"`
	}{"session.update", realtimeSession{
		Type: "realtime", Instructions: instructions, Tools: wireTools(tools, false),
		OutputModalities: []string{"audio"}, Audio: audioSettings{Input: input, Output: audioOutput{Format: pcm, Voice: voice}},
	}}
	var got realtimeSession
	if updateSession(ctx, conn, callID, request, &got) != nil || got.Type != "realtime" || !slices.Contains(got.OutputModalities, "audio") ||
		!validAudioFormat(got.Audio.Input.Format) || !validAudioFormat(got.Audio.Output.Format) || !p.checkInitialDetection(callID, mode, got.Audio.Input.TurnDetection) {
		return "", errProvider
	}
	return got.Audio.Output.Voice, nil
}

func validAudioFormat(format audioFormat) bool {
	return format.Type == "audio/pcm" && (format.Rate == 0 || format.Rate == SampleRate)
}

func wireTools(tools []contract.Tool, nested bool) []map[string]any {
	var out []map[string]any
	for _, t := range tools {
		function := map[string]any{"name": strings.ReplaceAll(t.Name, ".", "__"), "description": t.Description, "parameters": t.Parameters}
		if nested {
			out = append(out, map[string]any{"type": "function", "function": function})
		} else {
			function["type"] = "function"
			out = append(out, function)
		}
	}
	return out
}
