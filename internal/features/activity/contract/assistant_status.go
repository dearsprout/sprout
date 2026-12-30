package contract

import (
	"time"
)

type AssistantStatusCode string

const (
	AssistantOnline           AssistantStatusCode = "online"
	AssistantResponding       AssistantStatusCode = "responding"
	AssistantWorking          AssistantStatusCode = "working"
	AssistantAwaitingApproval AssistantStatusCode = "awaiting_approval"
)

const AssistantWorkingLabel = "努力工作中"

type AssistantActivity string

const (
	AssistantSettingGoal     AssistantActivity = "setting_goal"
	AssistantCreatingFile    AssistantActivity = "creating_file"
	AssistantEditingFile     AssistantActivity = "editing_file"
	AssistantSearchingMemory AssistantActivity = "searching_memory"
	AssistantCreatingImage   AssistantActivity = "creating_image"
)

func (a AssistantActivity) Description() string {
	switch a {
	case AssistantSettingGoal:
		return "设置目标"
	case AssistantCreatingFile:
		return "创建文件"
	case AssistantEditingFile:
		return "编辑文件"
	case AssistantSearchingMemory:
		return "查找记忆"
	case AssistantCreatingImage:
		return "生成图片"
	default:
		return ""
	}
}

// AssistantStatus is a current view of a root session's work, independent of
// service health and the assistant's profile.
type AssistantStatus struct {
	SessionID             string              `json:"sessionId"`
	Status                AssistantStatusCode `json:"status"`
	Label                 string              `json:"label"`
	ActivityDescription   string              `json:"activityDescription,omitempty"`
	MessageID             string              `json:"messageId,omitempty"`
	WorkID                string              `json:"workId,omitempty"`
	WorkKind              string              `json:"workKind,omitempty"`
	RunningCount          int                 `json:"runningCount"`
	QueuedCount           int                 `json:"queuedCount"`
	RecoveringCount       int                 `json:"recoveringCount"`
	AwaitingApprovalCount int                 `json:"awaitingApprovalCount,omitempty"`
	WaitingApprovalID     string              `json:"waitingApprovalId,omitempty"`
	Revision              string              `json:"revision"`
	UpdatedAt             *time.Time          `json:"updatedAt,omitempty"`
	ObservedAt            time.Time           `json:"observedAt"`
	ValidUntil            time.Time           `json:"expiresAt"`
}
