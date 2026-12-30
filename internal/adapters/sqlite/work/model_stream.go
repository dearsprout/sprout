package work

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"strings"
	"time"
)

// modelOutput is a lease-owned projection, not replayable answer content.
// It lives in work metadata so checkpoints cannot resurrect an ended stream.
type modelOutput struct {
	AttemptID string   `json:"attemptId"`
	Items     []string `json:"items"`
}

func (s *WorkStore) ModelStreamEvent(ctx context.Context, work workdata.Work, event runagent.Event) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var raw, phase, kind string
		if err := tx.QueryRowContext(ctx, `SELECT metadata_json,phase,kind FROM active_work_items WHERE work_id=?1`, work.ID).Scan(&raw, &phase, &kind); err != nil {
			return err
		}
		var meta struct {
			Output       modelOutput `json:"modelOutput"`
			Recipient    string      `json:"delegationRecipientId"`
			Continuation bool        `json:"delegationContinuation"`
			Onboarding   string      `json:"onboardingPhase"`
		}
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			return err
		}
		if work.VoiceCallID != "" || kind != "chat" || meta.Recipient != "" || meta.Continuation || meta.Onboarding != "" {
			return nil
		}
		if event.AttemptID == "" {
			return fmt.Errorf("model stream requires an inference ID")
		}
		output := meta.Output
		before := len(output.Items) > 0
		switch event.Kind {
		case runagent.InferenceStarted:
			if phase != "model" {
				return recorderr.ErrConflict
			}
			output = modelOutput{AttemptID: event.AttemptID, Items: []string{}}
		case runagent.TextDelta, runagent.ItemCompleted, runagent.InferenceComplete:
			// Late events from a preceding inference cannot change the current status.
			if phase != "model" || event.AttemptID != output.AttemptID {
				return nil
			}
			switch event.Kind {
			case runagent.TextDelta:
				id := strings.TrimSpace(event.ItemID)
				if id == "" {
					return fmt.Errorf("model output requires an item ID")
				}
				if slices.Contains(output.Items, id) {
					return nil
				}
				output.Items = append(output.Items, id)
			case runagent.ItemCompleted:
				output.Items = slices.DeleteFunc(output.Items, func(id string) bool { return id == strings.TrimSpace(event.ItemID) })
			case runagent.InferenceComplete:
				output = modelOutput{Items: []string{}}
			}
		default:
			return fmt.Errorf("unknown model stream event %q", event.Kind)
		}
		data, err := json.Marshal(output)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_set(metadata_json,'$.modelOutput',json(?2)),updated_at=CASE WHEN ?3 THEN utc_now() ELSE updated_at END WHERE work_id=?1`, work.ID, string(data), before != (len(output.Items) > 0))
		return err
	})
}

// PublishIntermediateMessage publishes the full assistant text accompanying tool calls.
// Deterministic message IDs keyed by (work.ID, round) keep retries idempotent.
func (s *WorkStore) PublishIntermediateMessage(ctx context.Context, work workdata.Work, round int, text string) error {
	if strings.TrimSpace(text) == "" || round < 1 {
		return nil
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var raw, kind string
		if err := tx.QueryRowContext(ctx, `SELECT metadata_json,kind FROM active_work_items WHERE work_id=?1`, work.ID).Scan(&raw, &kind); err != nil {
			return err
		}
		var meta struct {
			Recipient    string `json:"delegationRecipientId"`
			Continuation bool   `json:"delegationContinuation"`
			Onboarding   string `json:"onboardingPhase"`
		}
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			return err
		}
		if work.VoiceCallID != "" || kind != "chat" || work.Scheduled || meta.Recipient != "" || meta.Continuation || meta.Onboarding != "" {
			return nil
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("sprout:intermediate:%s:%d", work.ID, round)))
		messageID := hex.EncodeToString(sum[:16])
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_messages WHERE message_id=?1)`, messageID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		text, refs, err := transaction.InlineReferences(ctx, tx, work, text, chatdata.MaxMessageCards)
		if err != nil || strings.TrimSpace(text) == "" {
			return err
		}
		if len(refs) > 0 {
			_, err = transaction.AppendCardMessage(ctx, tx, work.SessionID, work.ID, chatdata.Message{ID: messageID, Role: "assistant", Text: text, Cards: refs})
			return err
		}
		return transaction.AppendEventAt(ctx, tx, work.SessionID, work.ID, "message.created", text, "assistant", nil, messageID, time.Now().UTC())
	})
}
