package contract

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const (
	Active          = "active"
	Paused          = "paused"
	Completed       = "completed"
	Archived        = "archived"
	Created         = "created"
	Progress        = "progress"
	PageSize        = 30
	MaxBodyBytes    = 64 << 10
	MaxTitleBytes   = 240
	MaxSummaryBytes = 1024
)

type Goal struct {
	SourceSessionID string                `json:"sourceSessionId"`
	AttentionKind   string                `json:"attentionKind"`
	NextDueAt       *time.Time            `json:"nextDueAt"`
	FollowUpAt      *time.Time            `json:"followUpAt"`
	ID              string                `json:"id"`
	ParentGoalID    string                `json:"parentGoalId,omitempty"`
	Source          Source                `json:"source"`
	TrackingKey     string                `json:"trackingKey,omitempty"`
	Body            string                `json:"body"`
	Title           string                `json:"title,omitempty"`
	Summary         string                `json:"summary,omitempty"`
	Category        workdata.GoalCategory `json:"category,omitempty"`
	Status          string                `json:"status"`
	Revision        int64                 `json:"revision"`
	CreatedAt       *time.Time            `json:"createdAt,omitempty"`
	UpdatedAt       *time.Time            `json:"updatedAt,omitempty"`
	LastEventAt     *time.Time            `json:"lastEventAt,omitempty"`
}

type Source string

const (
	UserGoal          Source = "user_goal"
	AssistantTracking Source = "assistant_tracking"
)

type Snapshot struct {
	Goals    []Goal `json:"goals"`
	Tracking []Goal `json:"tracking"`
}

type OwnedGoal struct {
	SessionID string `json:"sessionId"`
	Goal
}

type OwnerSnapshot struct {
	Goals    []OwnedGoal `json:"goals"`
	Tracking []OwnedGoal `json:"tracking"`
	Revision int64       `json:"revision"`
}

type OwnerEvent struct {
	Seq       int64     `json:"seq"`
	SessionID string    `json:"sessionId"`
	GoalID    string    `json:"goalId"`
	Change    string    `json:"change"`
	EntryID   string    `json:"entryId,omitempty"`
	At        time.Time `json:"createdAt"`
}

type Metadata struct {
	Title    *string                `json:"title,omitempty"`
	Summary  *string                `json:"summary,omitempty"`
	Category *workdata.GoalCategory `json:"category,omitempty"`
}

type Creation struct {
	FollowUpAt   *time.Time `json:"-"`
	ID           string     `json:"id,omitempty"`
	ParentGoalID string     `json:"parentGoalId,omitempty"`
	Body         string     `json:"body"`
	Metadata
}

type Change struct {
	// A nil outer pointer preserves the time. A nil inner pointer clears it.
	FollowUpAt **time.Time `json:"-"`
	Revision   int64       `json:"revision"`
	Body       *string     `json:"body,omitempty"`
	Status     *string     `json:"status,omitempty"`
	Metadata
}

type Entry struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	Title string    `json:"title,omitempty"`
	Body  string    `json:"body"`
	At    time.Time `json:"at"`
}

type Cursor struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

func ValidateText(text string) error {
	if !validText(text, MaxBodyBytes) {
		return fmt.Errorf("%w: goal text must be non-empty and at most 64 KiB", recorderr.ErrInvalid)
	}
	return nil
}

func validText(text string, limit int) bool {
	return len(text) <= limit && utf8.ValidString(text) && !strings.ContainsRune(text, '\x00') && strings.TrimSpace(text) != ""
}

func (m Metadata) validate() error {
	if m.Title != nil && !validText(*m.Title, MaxTitleBytes) {
		return fmt.Errorf("%w: goal title must be non-empty and at most %d bytes", recorderr.ErrInvalid, MaxTitleBytes)
	}
	if m.Summary != nil && !validText(*m.Summary, MaxSummaryBytes) {
		return fmt.Errorf("%w: goal summary must be non-empty and at most %d bytes", recorderr.ErrInvalid, MaxSummaryBytes)
	}
	if m.Category != nil && !m.Category.Valid() {
		return fmt.Errorf("%w: invalid goal category", recorderr.ErrInvalid)
	}
	return nil
}

func (c Creation) Validate() error {
	if err := ValidateText(c.Body); err != nil {
		return err
	}
	if parent := c.ParentGoalID; parent != "" && (parent == c.ID || strings.TrimSpace(parent) == "" ||
		!utf8.ValidString(parent) || utf8.RuneCountInString(parent) > 128 || strings.ContainsFunc(parent, unicode.IsControl)) {
		return fmt.Errorf("%w: invalid parent goal ID", recorderr.ErrInvalid)
	}
	return c.Metadata.validate()
}

func (c Creation) DisplayText() (title, summary string) {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(c.Body), "\n")
	title = shortText(strings.TrimSpace(firstLine), MaxTitleBytes)
	summary = shortText(strings.Join(strings.Fields(c.Body), " "), MaxSummaryBytes)
	if c.Title != nil {
		title = *c.Title
	}
	if c.Summary != nil {
		summary = *c.Summary
	}
	return title, summary
}

func shortText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const ellipsis = "…"
	end := limit - len(ellipsis)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.TrimSpace(text[:end]) + ellipsis
}

func (c Creation) Matches(goal Goal) bool {
	return c.Body == goal.Body &&
		(c.Title == nil || *c.Title == goal.Title) &&
		(c.Summary == nil || *c.Summary == goal.Summary) &&
		(c.Category == nil || *c.Category == goal.Category)
}

func (c Change) Validate() error {
	if c.Revision < 1 || (c.Body == nil && c.Status == nil && c.FollowUpAt == nil && c.Title == nil && c.Summary == nil && c.Category == nil) {
		return fmt.Errorf("%w: provide a revision and at least one change", recorderr.ErrInvalid)
	}
	if c.Body != nil {
		if err := ValidateText(*c.Body); err != nil {
			return err
		}
	}
	if c.Status != nil {
		switch *c.Status {
		case Active, Paused, Completed, Archived:
		default:
			return fmt.Errorf("%w: use active, paused, completed or archived", recorderr.ErrInvalid)
		}
	}
	return c.Metadata.validate()
}
