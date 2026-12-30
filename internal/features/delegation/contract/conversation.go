package contract

import (
	"context"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// ConversationStore defines storage needed by the conversation tool handlers.
type ConversationStore interface {
	Messages(context.Context, string, int) ([]chatdata.Message, error)
	Submit(context.Context, workdata.Submission) (workdata.Work, error)
	DelegationTasks(context.Context, TaskQuery) ([]TaskRecord, error)
	WorkByID(context.Context, string, string) (workdata.Work, error)
	CancelWork(context.Context, string) error
}
