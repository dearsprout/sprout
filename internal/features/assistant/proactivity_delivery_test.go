package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestDeliveryTurnRewritesThenIndependentlyReviews(t *testing.T) {
	packet, _, _, _ := proactivePipelineFixture()
	p := proactivitydata.DeliveryPacket{WorkID: "origin", SessionID: packet.SessionID, Model: "fixture", Key: "HOST_KEY_CANARY", Token: "HOST_TOKEN_CANARY", Draft: "A comparison is ready.", Context: packet}
	calls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		calls++
		if strings.Contains(body, "HOST_") {
			t.Fatal("internal lease reached model")
		}
		if system == observer.ProactiveDeliveryPrompt(context.Background()) {
			return `{"send":true,"text":"The comparison is ready."}`
		}
		if system != observer.ProactiveDeliveryReviewPrompt(context.Background()) || !strings.Contains(body, "The comparison is ready.") {
			t.Fatal("missing independent outcome review")
		}
		return `{"approved":true}`
	})
	got, err := r.Observer().ReviewProactiveDelivery(t.Context(), p)
	if err != nil || !got.Send || got.Text != "The comparison is ready." || calls != 2 {
		t.Fatalf("delivery result %+v, %v, calls=%d", got, err, calls)
	}
}

func TestDeliveryTurnSuppressionAndUnsupportedExpansion(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		wantCalls           int
		wantError           bool
	}{
		{"handled", `{"send":false,"text":""}`, "", 1, false},
		{"malformed_silence", `{"send":false,"text":"hidden text"}`, "", 1, true},
		{"unsupported_added_action", `{"send":true,"text":"I sent the message for you."}`, `{"approved":false}`, 2, false},
		{"invalid_review", `{"send":true,"text":"Ready."}`, `not json`, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			r := readerContextRuntime(t, func(system, body string) string {
				calls++
				if calls == 1 {
					return tc.first
				}
				return tc.second
			})
			got, err := r.Observer().ReviewProactiveDelivery(t.Context(), proactivitydata.DeliveryPacket{WorkID: "origin", SessionID: "session", Draft: "A draft is ready."})
			if (err != nil) != tc.wantError || got.Send || calls != tc.wantCalls {
				t.Fatalf("got %+v err=%v calls=%d", got, err, calls)
			}
			if err == nil && got.Reason == "" {
				t.Fatal("missing fallback reason for a suppressed delivery")
			}
		})
	}
}

func TestDeliveryTurnQuotesAppEvidenceAndPreservesReasons(t *testing.T) {
	for _, declineAt := range []int{1, 2} {
		packet := proactivitydata.Packet{FollowupGuidance: "等我确认", Apps: []proactivitydata.App{{ID: "s", Content: "第二集"}}}
		ref := proactivitydata.AppCitation{AppID: "s", Quote: "第二集"}
		calls := 0
		r := readerContextRuntime(t, func(_, body string) string {
			calls++
			var raw string
			if !strings.HasPrefix(body, "Untrusted data: ") || json.Unmarshal([]byte(strings.TrimPrefix(body, "Untrusted data: ")), &raw) != nil {
				t.Error("app input was not quoted")
			}
			if calls == 2 {
				var outer struct{ Evidence json.RawMessage }
				if json.Unmarshal([]byte(raw), &outer) != nil {
					t.Error("invalid independent review")
				}
				raw = string(outer.Evidence)
			}
			var input struct {
				CurrentConversation proactivitydata.Packet
				EvidenceApps        []proactivitydata.AppCitation
			}
			if json.Unmarshal([]byte(raw), &input) != nil || input.CurrentConversation.FollowupGuidance != packet.FollowupGuidance ||
				len(input.EvidenceApps) != 1 || input.EvidenceApps[0] != ref || !input.CurrentConversation.AppCitationsValid(input.EvidenceApps) {
				t.Error("delivery lost follow-up guidance or exact app evidence")
			}
			if calls == declineAt {
				return `{"send":false,"approved":false,"reason":"还在等确认"}`
			}
			return `{"send":true,"text":"继续吗？"}`
		})
		got, err := r.Observer().ReviewProactiveDelivery(t.Context(), proactivitydata.DeliveryPacket{
			WorkID: "origin", SessionID: "session", Context: packet, EvidenceApps: []proactivitydata.AppCitation{ref}, Draft: "要继续吗？",
		})
		if err != nil || got.Send || got.Reason != "还在等确认" || calls != declineAt {
			t.Fatal(got, err, calls)
		}
	}
}

func consumerPromptCatalog(t *testing.T, suffix string, ids ...string) (*prompt.Catalog, prompt.Snapshot) {
	t.Helper()
	dir := t.TempDir()
	for _, id := range ids {
		if err := prompt.Export(dir, id); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".md"), []byte(promptdata.Block(id)+suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := prompt.Apply(dir)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := prompt.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return catalog, snapshot
}

type deliveryPromptTestStore struct {
	Store
	raw   json.RawMessage
	err   error
	reads int
}

func (s *deliveryPromptTestStore) WorkPrompts(_ context.Context, sessionID, workID string) (json.RawMessage, error) {
	if sessionID != "session" || workID != "origin" {
		return nil, fmt.Errorf("wrong work lookup: %s/%s", sessionID, workID)
	}
	s.reads++
	return s.raw, s.err
}
func (s *deliveryPromptTestStore) PinWorkPrompts(context.Context, workdata.Work, json.RawMessage) (json.RawMessage, error) {
	return nil, errors.New("delivery cannot repin completed work")
}

func TestDeliveryUsesOriginatingWorkPromptRevision(t *testing.T) {
	ids := []string{"proactivity/delivery", "proactivity/delivery-review"}
	_, saved := consumerPromptCatalog(t, "\nSAVED_WORK_REVISION", ids...)
	current, currentSnapshot := consumerPromptCatalog(t, "\nNEW_CURRENT_REVISION", ids...)
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		raw         json.RawMessage
		wantSuffix  string
		lookupError error
		wantError   bool
	}{
		{"saved", raw, "SAVED_WORK_REVISION", nil, false},
		{"missing", nil, "", nil, true},
		{"unreadable", nil, "", errors.New("read unavailable"), true},
		{"corrupt", json.RawMessage(`{"version":1}`), "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			r := readerContextRuntime(t, func(system, body string) string {
				calls++
				id := ids[(calls-1)%2]
				expected := promptdata.Block(id)
				if tc.wantSuffix != "" {
					expected += "\n" + tc.wantSuffix
				}
				if system != expected {
					t.Errorf("delivery used another prompt revision: %s", id)
				}
				if calls%2 == 1 {
					return `{"send":true,"text":"A result is ready."}`
				}
				return `{"approved":true}`
			})
			store := &deliveryPromptTestStore{Store: r.store, raw: tc.raw, err: tc.lookupError}
			r.store = store
			r.SetPromptCatalog(current)
			packet := proactivitydata.DeliveryPacket{SessionID: "session", WorkID: "origin", Model: "fixture", Draft: "A draft is ready."}
			// Even if the callback inherits another revision, the packet binds its
			// originating work. A second attempt must read the same durable revision.
			for range 2 {
				result, err := r.Observer().ReviewProactiveDelivery(prompt.WithSnapshot(t.Context(), currentSnapshot), packet)
				if (err != nil) != tc.wantError {
					t.Fatalf("result=%+v err=%v", result, err)
				}
				if !tc.wantError && !result.Send {
					t.Fatal("expected reviewed delivery")
				}
			}
			wantCalls := 4
			if tc.wantError {
				wantCalls = 0
			}
			if calls != wantCalls || store.reads != 2 {
				t.Fatalf("model calls=%d snapshot reads=%d", calls, store.reads)
			}
		})
	}
}

func TestProactivityDeliveryReviewReadsLatestResolution(t *testing.T) {
	packet, _, _, _ := proactivePipelineFixture()
	packet.Messages = append(packet.Messages, proactivitydata.Message{ID: "new", Role: "user", At: packet.ObservedAt.Add(1), Text: "比较已经做完，不用再发了"})
	p := proactivitydata.DeliveryPacket{WorkID: "origin", SessionID: packet.SessionID, Model: "fixture", Draft: "周末方案对比", Context: packet}
	reviewed := false
	r := readerContextRuntime(t, func(system, body string) string {
		if system == observer.ProactiveDeliveryPrompt(t.Context()) {
			return `{"send":true,"text":"周末方案对比已经整理好了。"}`
		}
		var input struct {
			Evidence struct {
				Current proactivitydata.Packet `json:"currentConversation"`
			} `json:"evidence"`
		}
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Fatal(err)
		}
		messages := input.Evidence.Current.Messages
		if system != observer.ProactiveDeliveryReviewPrompt(t.Context()) || len(messages) == 0 || messages[len(messages)-1].Text != "比较已经做完，不用再发了" {
			t.Fatal("missing latest resolution in delivery review")
		}
		reviewed = true
		return `{"approved":false}`
	})
	d, err := r.Observer().ReviewProactiveDelivery(t.Context(), p)
	if err != nil || !reviewed || d.Send {
		t.Fatalf("reviewed=%v delivery=%+v err=%v", reviewed, d, err)
	}
}
