package voice

import (
	"context"
	"errors"
	"log/slog"

	record "github.com/dearsprout/sprout/internal/shared/record"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

func notifyApproval(ctx context.Context, tool contract.ToolCall, pending contract.PendingApproval) context.CancelFunc {
	valid, dismiss := context.WithCancel(ctx)
	if !pending.Oral {
		pending.Question = "这项操作需要你在聊天里的卡片上确认。"
	}
	tool.Notify(valid, pending)
	return dismiss
}

type answerStore interface {
	RecordVoiceAnswer(context.Context, contract.Session, contract.PendingApproval, contract.VoiceAnswer) error
}

// Answer only links a transcript to a pending question. The resumed work
// performs its own review with its original prompt snapshot.
func (s *Service) Answer(ctx context.Context, call contract.Session, a contract.PendingApproval, answer contract.VoiceAnswer) {
	store, ok := s.Store.(answerStore)
	if !ok || !a.Oral || a.CallID != call.CallID || answer.ItemID == "" || ctx.Err() != nil {
		return
	}
	if err := store.RecordVoiceAnswer(ctx, call, a, answer); err != nil && ctx.Err() == nil && !errors.Is(err, record.ErrConflict) {
		slog.WarnContext(ctx, "voice answer could not be recorded", "work_id", a.WorkID, "approval_id", a.ID)
	}
}
