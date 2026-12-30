package realtime

import (
	"context"
	"testing"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type confirmationCapture struct{ answers []contract.VoiceAnswer }

func (c *confirmationCapture) Answer(_ context.Context, _ contract.Session, _ contract.PendingApproval, answer contract.VoiceAnswer) {
	c.answers = append(c.answers, answer)
}

func TestCorrelateQuestionAndTranscriptOnce(t *testing.T) {
	for _, kind := range []string{"unrelated reply", "interrupted", "screen", "hangup", "wrong call", "duplicate", "ASR failure"} {
		t.Run(kind, func(t *testing.T) {
			c := &confirmationCapture{}
			g := &confirmation{call: contract.Session{CallID: "c"}, responder: c}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			n := notice{ctx, contract.PendingApproval{ID: "a", CallID: "c", Question: "读证书", Oral: kind != "screen"}}
			if kind == "wrong call" {
				n.card.CallID = "b"
			}
			g.begin(n)
			g.provider(providerEvent{Type: "response.created", Response: &providerResponse{ID: "q"}})
			if !g.isNotice("q") {
				t.Fatal("lost reminder identity")
			}
			if kind == "hangup" {
				cancel()
			}
			if kind == "interrupted" {
				g.provider(providerEvent{Type: "sprout.interrupt", ResponseID: "q"})
			}
			if kind == "ASR failure" {
				g.provider(providerEvent{Type: "input_audio_buffer.committed", ItemID: "blank"})
				g.provider(providerEvent{Type: "conversation.item.input_audio_transcription.failed", ItemID: "blank"})
			}
			g.provider(providerEvent{Type: "input_audio_buffer.committed", ItemID: "a"})
			g.provider(providerEvent{Type: "response.created", Response: &providerResponse{ID: "later"}})
			e := providerEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: "a", Transcript: "明儿下不下雨"}
			g.provider(e)
			if kind == "duplicate" {
				g.begin(n)
				g.provider(providerEvent{Type: "response.created", Response: &providerResponse{ID: "q2"}})
				g.provider(e)
			}
			if kind == "screen" || kind == "hangup" || kind == "wrong call" {
				if len(c.answers) > 0 {
					t.Fatal(c.answers)
				}
				return
			}
			if len(c.answers) != 1 || c.answers[0].ResponseID != "q" || c.answers[0].Interrupted != (kind == "interrupted") {
				t.Fatal(c.answers)
			}
		})
	}
}
