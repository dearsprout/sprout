package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"time"
)

const (
	Full           = "full"
	SelectedItems  = "selectedItems"
	Building       = "building"
	Failed         = "failed"
	NeedsUserInput = "needs_user_input"
	Completed      = "completed"
)

var ErrRecentExecution = errors.New("this idea was already started in this conversation")

type Summary struct {
	ExpiresAt *time.Time           `json:"expiresAt,omitempty"`
	Category  string               `json:"category"`
	Icon      string               `json:"icon,omitempty"`
	ID        string               `json:"id"`
	Title     string               `json:"title"`
	Summary   string               `json:"summary"`
	Kind      chatdata.SessionKind `json:"kind"`
}

type Preview struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

type Item struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Summary    string `json:"summary"`
	Selectable bool   `json:"selectable"`
}

type Detail struct {
	Summary
	Preview Preview `json:"preview"`
	Items   []Item  `json:"items"`
}

// The model can omit the icon or return a malformed hint. Preserve the
// validation of every other field while ignoring just that hint.
func (d *Detail) UnmarshalJSON(data []byte) error {
	type plain Detail
	var row struct {
		plain
		Icon json.RawMessage `json:"icon"`
	}
	if err := json.Unmarshal(data, &row); err != nil {
		return err
	}
	*d = Detail(row.plain)
	if len(row.Icon) > 0 {
		_ = json.Unmarshal(row.Icon, &d.Icon)
	}
	return nil
}

type ExecuteInput struct {
	SessionID string   `json:"sessionId"`
	RequestID string   `json:"requestId"`
	Mode      string   `json:"mode,omitempty"`
	ItemIDs   []string `json:"itemIds,omitempty"`
}

type Execution struct {
	ID                 string           `json:"id"`
	RequestID          string           `json:"requestId"`
	IdeaID             string           `json:"ideaId"`
	SessionID          string           `json:"sessionId"`
	Status             string           `json:"status"`
	Mode               string           `json:"mode"`
	ItemIDs            []string         `json:"itemIds,omitempty"`
	App                chatdata.Session `json:"app"`
	UserMessageID      string           `json:"userMessageId"`
	AssistantMessageID string           `json:"assistantMessageId"`
	CreatedAt          time.Time        `json:"createdAt"`
}

type Plan struct {
	Review          *Assessment
	SelectedItemIDs []string
	Idea            Summary
	FilePath        string
	FileBody        string
	Brief           *appsdata.Brief
}

func (input ExecuteInput) Normalize() (ExecuteInput, error) {
	if input.Mode == "" {
		input.Mode = Full
	}
	switch input.Mode {
	case Full:
		if len(input.ItemIDs) != 0 {
			return ExecuteInput{}, fmt.Errorf("%w: itemIds requires selectedItems mode", recorderr.ErrInvalid)
		}
	case SelectedItems:
		if len(input.ItemIDs) == 0 || len(input.ItemIDs) > 32 {
			return ExecuteInput{}, fmt.Errorf("%w: provide between 1 and 32 itemIds", recorderr.ErrInvalid)
		}
		input.ItemIDs = slices.Clone(input.ItemIDs)
		slices.Sort(input.ItemIDs)
		if count := len(input.ItemIDs); len(slices.Compact(input.ItemIDs)) != count {
			return ExecuteInput{}, fmt.Errorf("%w: itemIds must be unique", recorderr.ErrInvalid)
		}
	default:
		return ExecuteInput{}, fmt.Errorf("%w: unknown idea execution mode", recorderr.ErrInvalid)
	}
	return input, nil
}
