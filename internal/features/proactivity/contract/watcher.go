package contract

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Watcher struct {
	CreatedByWorkID string     `json:"-"`
	ID              string     `json:"id"`
	SessionID       string     `json:"sessionId"`
	SessionTitle    string     `json:"sessionTitle"`
	Name            string     `json:"name"`
	Prompt          string     `json:"prompt"`
	Trigger         string     `json:"trigger"`
	Interval        int        `json:"intervalSeconds"`
	Timeout         int        `json:"timeoutSeconds"`
	Enabled         bool       `json:"isEnabled"`
	DisabledReason  string     `json:"disabledReason"`
	LastRunAt       *time.Time `json:"lastRunAt"`
	LastStatus      string     `json:"lastStatus"`
	NextRunAt       *time.Time `json:"nextRunAt"`
	CreatedAt       time.Time  `json:"createdAt"`
	Revision        int64      `json:"revision"`
	Match           string     `json:"match,omitempty"`
	Notification    string     `json:"notification,omitempty"`
	ScriptPath      string     `json:"scriptPath,omitempty"`
	Script          string     `json:"script,omitempty"`
	SHA             string     `json:"scriptSha256,omitempty"`
	Authorization   string     `json:"-"`
	Failures        int        `json:"-"`
}

func (w Watcher) Matches(body string) bool {
	return w.Trigger == "event" && w.Match != "" && strings.Contains(body, w.Match)
}

func (w Watcher) Binding() string {
	b, _ := json.Marshal([]any{w.SessionID, w.ID, w.SHA, w.Interval, w.Timeout, w.Prompt})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (w Watcher) Authorized() bool {
	return w.Trigger == "script" && w.SHA == fmt.Sprintf("%x", sha256.Sum256([]byte(w.Script))) && w.Authorization == w.Binding()
}

type WatcherRun struct {
	Seq        int64     `json:"seq"`
	StartedAt  time.Time `json:"startedAt"`
	Trigger    string    `json:"trigger"`
	Status     string    `json:"status"`
	ExitCode   *int      `json:"exitCode"`
	DurationMS int64     `json:"durationMs"`
	Stderr     string    `json:"stderr"`
	Error      string    `json:"error"`
}

type WatcherEvent struct {
	Seq int64  `json:"seq"`
	ID  string `json:"id"`
}

type WatcherStore interface {
	PreviewWatchers(context.Context, string, string, string) ([]Watcher, error)
	Watchers(context.Context, string) ([]Watcher, int64, error)
	Watcher(context.Context, string, string) (Watcher, error)
	WatcherRuns(context.Context, string, string) ([]WatcherRun, error)
	SaveWatcher(context.Context, Watcher, *WatcherRun, []byte, int64) error
	DeleteWatcher(context.Context, string, string, int64) error
	SetWatcherEnabled(context.Context, string, string, int64, bool) error
}

type ScriptOutput struct {
	Stdout, State []byte
	Stderr        string
	ExitCode      *int
}

type ScriptHost interface {
	ReadScript(string) (string, error)
	RunScript(context.Context, Watcher, []byte) (ScriptOutput, error)
}

type Observation struct {
	Status  string          `json:"status"`
	Summary string          `json:"summary,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type WatcherResult struct {
	WatcherRun
	Observation `json:"observation"`
	State       []byte    `json:"-"`
	Next        time.Time `json:"-"`
	StopReason  string    `json:"-"`
}

type ScriptStore interface {
	WatcherStore
	DueWatchers(context.Context, time.Time) ([]Watcher, error)
	WatcherInput(context.Context, Watcher, int64, bool) ([]byte, error)
	FinishWatcher(context.Context, Watcher, WatcherResult) error
	ConsumeWatcherReview(context.Context, string, string, [32]byte) (int64, error)
}
