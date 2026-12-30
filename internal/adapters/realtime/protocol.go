package realtime

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"strings"
	"unicode"
)

const (
	SampleRate         = 24000
	MaxInputBytes      = 9600
	ClientFrameLimit   = 16 << 10
	providerFrameLimit = 512 << 10
)

var errFrame = errors.New("invalid realtime frame")

type clientFrame struct {
	Type         string              `json:"type"`
	EventID      string              `json:"event_id,omitempty"`
	Audio        string              `json:"audio,omitempty"`
	ResponseID   string              `json:"response_id,omitempty"`
	ItemID       string              `json:"item_id,omitempty"`
	ContentIndex *int                `json:"content_index,omitempty"`
	AudioEndMS   *int                `json:"audio_end_ms,omitempty"`
	Playing      *bool               `json:"playing,omitempty"`
	Stats        map[string]*float64 `json:"stats,omitempty"`
	audible      bool
	samples      int
}

type mediaInput struct {
	Type         string              `json:"type"`
	EventID      string              `json:"eventId,omitempty"`
	Audio        string              `json:"audio,omitempty"`
	ResponseID   string              `json:"responseId,omitempty"`
	ItemID       string              `json:"itemId,omitempty"`
	ContentIndex *int                `json:"contentIndex,omitempty"`
	AudioEndMS   *int                `json:"audioEndMs,omitempty"`
	Playing      *bool               `json:"playing,omitempty"`
	Stats        map[string]*float64 `json:"stats,omitempty"`
}

func decodeClientFrame(data []byte) (clientFrame, error) {
	var received mediaInput
	decoder := json.NewDecoder(bytes.NewReader(data))
	var trailing json.RawMessage
	if decoder.Decode(&received) != nil || decoder.Decode(&trailing) != io.EOF || !validEventID(received.EventID) {
		return clientFrame{}, errFrame
	}
	result := clientFrame{Type: received.Type, EventID: received.EventID}
	switch received.Type {
	case "sprout.playback":
		if received.Playing == nil || len(data) > 256 {
			return clientFrame{}, errFrame
		}
		result.Playing = received.Playing
	case "sprout.audio_stats":
		if len(data) > 1024 || len(received.Stats) == 0 || len(received.Stats) > 10 {
			return clientFrame{}, errFrame
		}
		for key, n := range received.Stats {
			if n == nil || math.Abs(*n) > 1e9 {
				return clientFrame{}, errFrame
			}
			switch key {
			case "suppressedChunks", "passedChunks", "bargeIns":
				if *n < 0 || math.Trunc(*n) != *n {
					return clientFrame{}, errFrame
				}
			case "echoGain", "micDbfsP50", "micDbfsP95", "refDbfsP95",
				"bargeMicDbfs", "bargeThresholdDbfs", "bargeMatch":
			default:
				return clientFrame{}, errFrame
			}
		}
		result.Stats = received.Stats
	case "input_audio_buffer.append":
		samples, audible := pcmActivity(received.Audio, MaxInputBytes)
		if samples == 0 {
			return clientFrame{}, errFrame
		}
		result.Audio, result.audible, result.samples = received.Audio, audible, samples
	case "input_audio_buffer.commit", "input_audio_buffer.clear", "response.create":
	case "response.cancel":
		if !validEventID(received.ResponseID) {
			return clientFrame{}, errFrame
		}
		result.ResponseID = received.ResponseID
	case "conversation.item.truncate":
		if received.ItemID == "" || !validEventID(received.ItemID) || received.ContentIndex == nil || *received.ContentIndex != 0 ||
			received.AudioEndMS == nil || *received.AudioEndMS < 0 || int64(*received.AudioEndMS) > maxCallDuration.Milliseconds() {
			return clientFrame{}, errFrame
		}
		result.ItemID, result.ContentIndex, result.AudioEndMS = received.ItemID, received.ContentIndex, received.AudioEndMS
	default:
		return clientFrame{}, errFrame
	}
	return result, nil
}

func (f clientFrame) logStats(callID string) {
	fields := []any{"call_id", callID}
	for key, n := range f.Stats {
		fields = append(fields, key, *n)
	}
	slog.Info("voice audio stats", fields...)
}

func validEventID(value string) bool {
	return len(value) <= 128 && !strings.ContainsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func pcmActivity(value string, max int) (samples int, audible bool) {
	if value == "" || len(value) > base64.StdEncoding.EncodedLen(max) || strings.ContainsAny(value, "\r\n") {
		return 0, false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(data) == 0 || len(data) > max || len(data)%2 != 0 {
		return 0, false
	}
	// Count two milliseconds of samples above a small noise floor. Audio
	// below this threshold is still valid and passes through unchanged.
	const noiseFloor = 256
	remaining := SampleRate / 500
	for offset := 0; offset < len(data); offset += 2 {
		sample := int16(binary.LittleEndian.Uint16(data[offset:]))
		if sample >= noiseFloor || sample <= -noiseFloor {
			remaining--
			if remaining == 0 {
				return len(data) / 2, true
			}
		}
	}
	return len(data) / 2, false
}

type providerResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type providerEvent struct {
	CallID       string            `json:"call_id,omitempty"`
	Name         string            `json:"name,omitempty"`
	Arguments    string            `json:"arguments,omitempty"`
	Type         string            `json:"type"`
	EventID      string            `json:"event_id,omitempty"`
	ResponseID   string            `json:"response_id,omitempty"`
	ItemID       string            `json:"item_id,omitempty"`
	OutputIndex  *int              `json:"output_index,omitempty"`
	ContentIndex *int              `json:"content_index,omitempty"`
	AudioStartMS *int              `json:"audio_start_ms,omitempty"`
	AudioEndMS   *int              `json:"audio_end_ms,omitempty"`
	Delta        string            `json:"delta,omitempty"`
	Transcript   string            `json:"transcript,omitempty"`
	Response     *providerResponse `json:"response,omitempty"`
	Error        *struct {
		EventID string `json:"event_id,omitempty"`
	} `json:"error,omitempty"`
	audible bool
	samples int
}

type mediaEvent struct {
	Type         string            `json:"type"`
	EventID      string            `json:"eventId,omitempty"`
	ResponseID   string            `json:"responseId,omitempty"`
	ItemID       string            `json:"itemId,omitempty"`
	OutputIndex  *int              `json:"outputIndex,omitempty"`
	ContentIndex *int              `json:"contentIndex,omitempty"`
	AudioStartMS *int              `json:"audioStartMs,omitempty"`
	AudioEndMS   *int              `json:"audioEndMs,omitempty"`
	Delta        string            `json:"delta,omitempty"`
	Transcript   string            `json:"transcript,omitempty"`
	Response     *providerResponse `json:"response,omitempty"`
}

type mediaError struct {
	Error   string `json:"error"`
	Type    string `json:"type"`
	Code    string `json:"code"`
	EventID string `json:"eventId,omitempty"`
}

func decodeProviderEvent(data []byte) (any, error) {
	var event providerEvent
	if json.Unmarshal(data, &event) != nil || event.Type == "" {
		return nil, errFrame
	}
	switch event.Type {
	case "session.updated":
		var update detectionUpdate
		if json.Unmarshal(data, &update) != nil {
			return nil, errFrame
		}
		return update, nil
	case "response.audio.delta":
		event.Type = "response.output_audio.delta"
	case "response.audio.done":
		event.Type = "response.output_audio.done"
	case "response.audio_transcript.delta":
		event.Type = "response.output_audio_transcript.delta"
	case "response.audio_transcript.done":
		event.Type = "response.output_audio_transcript.done"
	}
	switch event.Type {
	case "response.function_call_arguments.done":
		if event.CallID == "" || !validEventID(event.CallID) || event.Name == "" || len(event.Name) > 128 || len(event.Arguments) > 12000 || !json.Valid([]byte(event.Arguments)) {
			return nil, errFrame
		}
	case "response.output_audio.delta":
		samples, audible := pcmActivity(event.Delta, 256<<10)
		if samples == 0 || event.ItemID == "" || event.ResponseID == "" ||
			event.OutputIndex == nil || *event.OutputIndex < 0 || event.ContentIndex == nil || *event.ContentIndex < 0 {
			return nil, errFrame
		}
		event.audible, event.samples = audible, samples
	case "response.output_audio.done", "response.output_audio_transcript.delta", "response.output_audio_transcript.done",
		"conversation.item.input_audio_transcription.delta", "conversation.item.input_audio_transcription.completed", "conversation.item.input_audio_transcription.failed", "conversation.item.truncated",
		"input_audio_buffer.speech_started", "input_audio_buffer.speech_stopped", "input_audio_buffer.committed", "input_audio_buffer.cleared",
		"response.created", "response.done":
	case "error":
		result := mediaError{Type: "error", Code: "provider_event_rejected"}
		if event.Error != nil && validEventID(event.Error.EventID) {
			result.EventID = event.Error.EventID
		}
		return result, nil
	default:
		return nil, nil
	}
	if event.Response != nil && (event.Response.ID == "" || !validEventID(event.Response.ID)) {
		return nil, errFrame
	}
	if !validEventID(event.EventID) || !validEventID(event.ItemID) || !validEventID(event.ResponseID) {
		return nil, errFrame
	}
	event.Error = nil
	return event, nil
}
