package contract

import (
	"errors"
	"time"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var (
	ErrSessionBusy             = errors.New("会话正忙")
	ErrSessionDependency       = errors.New("会话仍被引用")
	ErrPrimarySessionProtected = errors.New("主聊受保护，不能改名、置顶、归档或删除。")
	ErrPrimaryRequiredForTasks = errors.New("还有定时任务需要移交，请先创建主聊再试。")
)

type SessionChange struct {
	Title    *string `json:"title"`
	Pinned   *bool   `json:"pinned"`
	Archived *bool   `json:"archived"`
}

type SideChatPinPosition struct {
	BeforeChatID string `json:"beforeChatId"`
	AfterChatID  string `json:"afterChatId"`
}

// Anchor resolves a single relative position for a different conversation.
func (p SideChatPinPosition) Anchor(id string) (string, bool, error) {
	if (p.BeforeChatID == "") == (p.AfterChatID == "") || p.BeforeChatID == id || p.AfterChatID == id {
		return "", false, recorderr.ErrInvalid
	}
	if p.BeforeChatID != "" {
		return p.BeforeChatID, false, nil
	}
	return p.AfterChatID, true, nil
}

type SessionEvent struct {
	Icon      *AppIcon    `json:"icon"`
	Page      string      `json:"page,omitempty"`
	Revision  int64       `json:"revision"`
	SessionID string      `json:"sessionId"`
	Kind      SessionKind `json:"kind"`
	Operation string      `json:"operation"`
	At        time.Time   `json:"createdAt"`
}
