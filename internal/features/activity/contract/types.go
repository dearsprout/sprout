package contract

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

var ErrRefresh = errors.New("activity history changed; refresh required")

type Thread struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Subtitle           string `json:"subtitle"`
	StatusTitle        string `json:"status_title"`
	Icon               string `json:"icon"`
	Status             string `json:"status"`
	FinishStatus       string `json:"finish_status,omitempty"`
	FinishStatusReason string `json:"finish_status_reason,omitempty"`
	FinishMessage      string `json:"finish_message,omitempty"`
	CreatedAt          string `json:"created_at"`
	FinishedAt         string `json:"finished_at,omitempty"`
}

type Section struct {
	Current *workdata.Current `json:"current,omitempty"`
	Key     string            `json:"section_key"`
	Title   string            `json:"section_title"`
	Order   int               `json:"section_order"`
	Status  string            `json:"status"`
}

type Action struct {
	ID           string `json:"id"`
	Index        int64  `json:"action_index"`
	Seq          int64  `json:"action_seq"`
	AgentID      string `json:"agent_id,omitempty"`
	Icon         string `json:"icon"`
	Title        string `json:"title"`
	Subtitle     string `json:"subtitle"`
	Status       string `json:"status"`
	CreatedAt    string `json:"created_at"`
	SectionKey   string `json:"section_key"`
	SectionTitle string `json:"section_title"`
	SectionOrder int    `json:"section_order"`
}

type Details struct {
	Thread     Thread
	Sections   []Section
	Actions    []Action
	Lazy       bool
	Count      int
	NextCursor string
	Seq        int64
}

type Record struct {
	SessionID    string
	SessionTitle string
	SessionKind  string
	ID           string
	Type         string
	Timestamp    string
	Title        string
	Subtitle     string
	StatusTitle  string
	Status       string
	Details      Details
}

type List struct {
	Seq        int64
	Activities []Record
	NextCursor string
}

type Page struct {
	Actions    []Action
	Count      int
	NextCursor string
	Seq        int64
}

type Report struct {
	Action Action
	Text   string
	Next   *int
	Seq    int64
}

// Only activity.updated carries a thread delta. Directory notifications never
// include approval content, browser state or a deleted session's title.
type Update struct {
	IncomingID   string `json:"incoming_id,omitempty"`
	Status       string `json:"status,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	MailThreadID string `json:"mail_thread_id,omitempty"`
	Seq          int64  `json:"seq"`
	Kind         string `json:"kind"`
	SessionID    string `json:"session_id"`
	SessionTitle string `json:"session_title,omitempty"`
	SessionKind  string `json:"session_kind,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
	RunID        string `json:"run_id,omitempty"`
	*Delta
}

func (u Update) EventName() string { return u.Kind }

type Delta struct {
	Count      int       `json:"action_count"`
	ActivityID string    `json:"activity_id"`
	Thread     *Thread   `json:"thread,omitempty"`
	Sections   []Section `json:"sections"`
	Actions    []Action  `json:"actions_update"`
	Removed    []string  `json:"actions_removed"`
	Base       int64     `json:"actions_base_seq"`
	Refresh    bool      `json:"actions_refresh_required"`
}

type Query struct {
	Limit                int
	Cursor, Capabilities string
	Base                 *int64
}

// Snapshot stays inside the projection. Only Observation.Input is model-visible.
type Work struct {
	Current                              *workdata.Current
	ID, Parent, Agent, Kind, State       string
	ResumedTaskID                        string
	DelegationTitle, Text, Result, Error string
	Created, Updated                     string
	AwaitingInput, StopRequested         bool
}

func (w Work) Active() bool { return w.State == "queued" || w.State == "running" }

type Tool struct {
	Display                                              tooldata.Display
	ID, WorkID, Name, Arguments, Output, Status, Created string
	HasOutput                                            bool
}

type Snapshot struct {
	RootID, SessionID string
	Works             []Work
	Tools             []Tool
}

type Step struct {
	Action
	WorkID, Report string
	Summarize      bool
	IsCommand      bool
}

type Projection struct {
	Thread                 Thread
	Sections               []Section
	Steps                  []Step
	Phase, Request, Result string
}

type Operations struct {
	Displays tooldata.Displays
	Project  func(Snapshot) Projection
	Clean    func(string, int) string
	Summary  func(string) string
}

func Clip(s string, n int) string {
	r := []rune(strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "�"))
	if len(r) > n {
		return string(r[:n]) + "\n[内容截断]"
	}
	return string(r)
}

// RedactedJSON traverses the complete object before extracting bounded fields.
func RedactedJSON(s string) (any, bool) {
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil, false
	}
	return redact(v), true
}

// Redact common secret-bearing JSON fields before model context or reports.
func Safe(s string, n int) string {
	if v, ok := RedactedJSON(s); ok {
		b, _ := json.MarshalIndent(v, "", "  ")
		s = string(b)
	}
	s = secretAssignment.ReplaceAllString(s, "${1}[redacted]")
	s = bearerSecret.ReplaceAllString(s, "${1}[redacted]")
	return Clip(s, n)
}

var secretAssignment = regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|secret)\s*[=:]\s*)[^\s&"',;]+`)

var bearerSecret = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)

func redact(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "authorization") || strings.Contains(lower, "api_key") || strings.Contains(lower, "apikey") || strings.Contains(lower, "api-key") || strings.Contains(lower, "cookie") {
				x[k] = "[redacted]"
			} else {
				x[k] = redact(v)
			}
		}
		return x
	case []any:
		for i, v := range x {
			x[i] = redact(v)
		}
		return x
	default:
		return v
	}
}
