package realtime

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"slices"

	"github.com/coder/websocket"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

const omniInputRate = 16000

type omniFormat struct {
	Type          string `json:"type"`
	SampleRate    int    `json:"sample_rate"`
	SampleFormat  string `json:"sample_format,omitempty"`
	Channels      int    `json:"channels,omitempty"`
	Packing       string `json:"packing,omitempty"`
	ChannelLayout string `json:"channel_layout,omitempty"`
}

type omniAudio struct {
	Format omniFormat `json:"format"`
	Voice  string     `json:"voice,omitempty"`
}

type omniSession struct {
	Modalities              []string       `json:"modalities"`
	Instructions            string         `json:"instructions,omitempty"`
	TurnDetection           *turnDetection `json:"turn_detection"`
	InputAudioTranscription *struct {
		Model string `json:"model"`
	} `json:"input_audio_transcription,omitempty"`
	Audio struct {
		Input  omniAudio `json:"input"`
		Output omniAudio `json:"output"`
	} `json:"audio"`
	Voice             string `json:"voice,omitempty"`
	InputAudioFormat  string `json:"input_audio_format,omitempty"`
	OutputAudioFormat string `json:"output_audio_format,omitempty"`
}

type omniControl struct {
	Type    string      `json:"type"`
	Session omniSession `json:"session"`
}

func (p *RealtimeProvider) configureOmni(ctx context.Context, conn *websocket.Conn, mode contract.Mode, preferred, callID, instructions string, tools ...contract.Tool) (string, error) {
	voice := p.voice
	if p.SupportsVoice(preferred) {
		voice = preferred
	}
	if p.protocol == TokenPlanAudio {
		return p.configureTokenPlan(ctx, conn, mode, voice, callID, instructions, tools...)
	}
	request := omniControl{Type: "session.update"}
	session := &request.Session
	session.Instructions = instructions
	session.Modalities = []string{"text", "audio"}
	session.TurnDetection = p.detection(mode)
	if p.inputTranscriptionModel != "" {
		session.InputAudioTranscription = &struct {
			Model string `json:"model"`
		}{Model: p.inputTranscriptionModel}
	}
	session.Audio.Input.Format = omniFormat{Type: "pcm", SampleRate: omniInputRate, SampleFormat: "s16le", Channels: 1, Packing: "interleaved", ChannelLayout: "mono"}
	session.Audio.Output = omniAudio{Format: omniFormat{Type: "pcm", SampleRate: SampleRate}, Voice: voice}
	var got omniSession
	err := updateSession(ctx, conn, callID, request, &got)
	if err != nil || !slices.Contains(got.Modalities, "audio") ||
		!validOmniFormat(got.Audio.Input.Format, got.InputAudioFormat, omniInputRate) ||
		!validOmniFormat(got.Audio.Output.Format, got.OutputAudioFormat, SampleRate) ||
		!p.checkInitialDetection(callID, mode, got.TurnDetection) {
		return "", errProvider
	}
	if got.Audio.Output.Voice != "" {
		return got.Audio.Output.Voice, nil
	}
	if got.Voice != "" {
		return got.Voice, nil
	}
	return voice, nil
}

func (p *RealtimeProvider) configureTokenPlan(ctx context.Context, conn *websocket.Conn, mode contract.Mode, voice, callID, instructions string, tools ...contract.Tool) (string, error) {
	request := map[string]any{"type": "session.update", "session": map[string]any{
		"modalities": []string{"audio", "text"}, "instructions": instructions,
		"tools": wireTools(tools, true), "voice": voice, "input_audio_format": "pcm", "output_audio_format": "pcm", "turn_detection": p.detection(mode),
	}}
	var got omniSession
	err := updateSession(ctx, conn, callID, request, &got)
	// Token Plan uses fixed 16 kHz input and can omit the format from its
	// acknowledgement even when it accepted input_audio_format: pcm.
	inputFormatReported := got.Audio.Input.Format != (omniFormat{}) || got.InputAudioFormat != ""
	if err != nil || !slices.Contains(got.Modalities, "audio") ||
		inputFormatReported && !validOmniFormat(got.Audio.Input.Format, got.InputAudioFormat, omniInputRate) ||
		!validOmniFormat(got.Audio.Output.Format, got.OutputAudioFormat, SampleRate) ||
		!p.checkInitialDetection(callID, mode, got.TurnDetection) {
		return "", errProvider
	}
	if got.Voice != "" {
		return got.Voice, nil
	}
	return voice, nil
}

func validOmniFormat(format omniFormat, legacy string, rate int) bool {
	if format.Type == "" && format.SampleRate == 0 {
		return legacy == "pcm"
	}
	return format.Type == "pcm" && (format.SampleRate == 0 || format.SampleRate == rate) &&
		(format.Channels == 0 || format.Channels == 1) && (format.SampleFormat == "" || format.SampleFormat == "s16le")
}

// omniResampler keeps 24 kHz on the public media wire and averages input over
// each 16 kHz sample interval. The wire and ASR use separate cursors.
type omniResampler struct {
	samples [3]int32
	count   int
}

func (r *omniResampler) convert(frame *clientFrame) bool {
	switch frame.Type {
	case "input_audio_buffer.clear", "input_audio_buffer.commit":
		r.count = 0
	case "input_audio_buffer.append":
		dest := r.pcm(nil, frame.Audio)
		if len(dest) == 0 {
			return false
		}
		frame.Audio = base64.StdEncoding.EncodeToString(dest)
	}
	return true
}

func (r *omniResampler) pcm(dest []byte, audio string) []byte {
	src, _ := base64.StdEncoding.DecodeString(audio)
	if dest == nil {
		dest = make([]byte, 0, 4*((r.count+len(src)/2)/3))
	}
	for i := 0; i < len(src); i += 2 {
		r.samples[r.count] = int32(int16(binary.LittleEndian.Uint16(src[i:])))
		r.count++
		if r.count != 3 {
			continue
		}
		a, b, c := r.samples[0], r.samples[1], r.samples[2]
		dest = binary.LittleEndian.AppendUint16(dest, uint16(int16((2*a+b)/3)))
		dest = binary.LittleEndian.AppendUint16(dest, uint16(int16((b+2*c)/3)))
		r.count = 0
	}
	return dest
}
