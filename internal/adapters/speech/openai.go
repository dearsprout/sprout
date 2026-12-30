package speech

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"encoding/binary"
	"strings"
)

type openAITranscript struct {
	text     string
	complete bool
	failed   bool
}

func (s *ASRStream) configureOpenAI(ctx context.Context, model string) error {
	input := map[string]any{
		"format":         map[string]any{"type": "audio/pcm", "rate": 24000},
		"transcription":  map[string]string{"model": model},
		"turn_detection": nil,
	}
	request := map[string]any{"type": "session.update", "session": map[string]any{
		"type": "transcription", "audio": map[string]any{"input": input},
	}}
	if err := s.send(ctx, request); err != nil {
		return err
	}
	return s.wait(ctx, "session.updated")
}

// Interpolate continuously across chunk boundaries from the Sprout wire's 16 kHz.
func (s *ASRStream) resampleOpenAI(pcm []byte) []byte {
	dst := make([]byte, 0, len(pcm)*3/2+2)
	add := func(sample int32) { dst = binary.LittleEndian.AppendUint16(dst, uint16(int16(sample))) }
	for offset := 0; offset < len(pcm); offset += 2 {
		sample := int32(int16(binary.LittleEndian.Uint16(pcm[offset:])))
		switch {
		case !s.started:
			add(sample)
			s.started = true
		case s.hasSample:
			add((2*s.previous + sample) / 3)
			add(sample)
			s.hasSample = false
		default:
			add((s.previous + 2*sample) / 3)
			s.hasSample = true
		}
		s.previous = sample
	}
	return dst
}

// Each Sprout stream commits one turn. Match its ID even if recognition starts
// arriving before the commit acknowledgement.
func (s *ASRStream) readOpenAI(ctx context.Context) (contract.ASREvent, error) {
	for {
		event, err := s.next(ctx)
		if err != nil {
			return contract.ASREvent{}, err
		}
		switch event.Type {
		case "input_audio_buffer.committed":
			if s.turn != "" || event.ItemID == "" {
				return contract.ASREvent{}, errASR
			}
			s.turn = event.ItemID
		case "conversation.item.input_audio_transcription.delta",
			"conversation.item.input_audio_transcription.completed",
			"conversation.item.input_audio_transcription.failed":
			if event.ItemID == "" || s.turn != "" && event.ItemID != s.turn {
				continue
			}
			item, exists := s.pending[event.ItemID]
			if !exists && len(s.pending) >= 8 {
				return contract.ASREvent{}, errASR
			}
			switch event.Type {
			case "conversation.item.input_audio_transcription.delta":
				if !item.complete {
					item.text += event.Delta
				}
			case "conversation.item.input_audio_transcription.completed":
				item.text, item.complete = strings.TrimSpace(event.Transcript), true
			default:
				item.failed = true
			}
			if len(item.text) > 32<<10 {
				return contract.ASREvent{}, errASR
			}
			s.pending[event.ItemID] = item
		default:
			continue
		}
		item, ok := s.pending[s.turn]
		if !ok {
			continue
		}
		if item.failed {
			return contract.ASREvent{}, errASR
		}
		if item.complete {
			return contract.ASREvent{Type: "final", Text: item.text}, nil
		}
		if item.text != "" {
			return contract.ASREvent{Type: "partial", Text: item.text}, nil
		}
	}
}
