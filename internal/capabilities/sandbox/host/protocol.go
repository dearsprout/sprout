// Package host specifies process ownership, control and completion receipts.
package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	"strings"
)

// Owner comes from the runtime, never from model-supplied arguments. AgentID
// distinguishes child agents in one conversation; ActionID identifies exec's
// durable work/call/round effect. Instance isolation is the Manager root.
type Owner struct {
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id"`
	ActionID  string `json:"action_id"`
}

type Request struct {
	Unattended bool `json:"-"`
	// Prepared is host-only. A model cannot supply argv, choose the executable
	// path, or request a home mount through the JSON protocol.
	Prepared   *execcontract.Command `json:"-"`
	Command    string                `json:"command"`
	Stdin      *string               `json:"stdin,omitempty"`
	Cwd        string                `json:"workdir,omitempty"`
	Env        map[string]string     `json:"env,omitempty"`
	Background bool                  `json:"background,omitempty"`
	YieldMS    *int                  `json:"yield_ms,omitempty"`
	PTY        bool                  `json:"pty,omitempty"`
}

// Process states are running, completed and failed. Interrupted recovery
// reports failed with outcome_unknown and never replays the process.

type Log struct {
	execcontract.Result
	Offset     int      `json:"offset"`
	Limit      int      `json:"limit"`
	Lines      []string `json:"lines"`
	NextOffset int      `json:"nextOffset"`
	TotalLines int      `json:"totalLines"`
	Tail       string   `json:"tail"`
}

type InputResult struct {
	SessionID    string `json:"sessionId"`
	BytesWritten int    `json:"bytesWritten"`
	StdinClosed  bool   `json:"stdinClosed"`
}

// EncodeKeys validates the entire batch before returning bytes, so a bad token
// can never send a valid prefix. Sequences use conventional xterm encoding.
func EncodeKeys(keys []string) ([]byte, error) {
	if len(keys) == 0 || len(keys) > 256 {
		return nil, execcontract.ErrInvalid
	}
	named := map[string]string{
		"enter": "\r", "return": "\r", "tab": "\t", "escape": "\x1b", "esc": "\x1b", "space": " ", "backspace": "\x7f",
		"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D", "home": "\x1b[H", "end": "\x1b[F",
		"pageup": "\x1b[5~", "pagedown": "\x1b[6~", "insert": "\x1b[2~", "delete": "\x1b[3~",
		"f1": "\x1bOP", "f2": "\x1bOQ", "f3": "\x1bOR", "f4": "\x1bOS", "f5": "\x1b[15~", "f6": "\x1b[17~",
		"f7": "\x1b[18~", "f8": "\x1b[19~", "f9": "\x1b[20~", "f10": "\x1b[21~", "f11": "\x1b[23~", "f12": "\x1b[24~",
	}
	var out []byte
	for _, token := range keys {
		token = strings.ToLower(token)
		if v, ok := named[token]; ok {
			out = append(out, v...)
			continue
		}
		if len(token) == 3 && token[:2] == "c-" && token[2] >= 'a' && token[2] <= 'z' {
			out = append(out, token[2]-'a'+1)
			continue
		}
		return nil, fmt.Errorf("%w: unsupported terminal key", execcontract.ErrInvalid)
	}
	return out, nil
}

// Snapshot represents a process.list entry. Unavailable commands and PIDs
// stay null. A saved PID is never used to control a host.
type Snapshot struct {
	ID               string                      `json:"id"`
	Command          *string                     `json:"command"`
	PID              *int                        `json:"pid"`
	Cwd              string                      `json:"cwd"`
	Status           string                      `json:"status"`
	ExitCode         *int                        `json:"exitCode"`
	ExitSignal       *int                        `json:"exitSignal"`
	FailureKind      *string                     `json:"failureKind"`
	CoreDumped       *bool                       `json:"coreDumped"`
	Backgrounded     bool                        `json:"backgrounded"`
	DurationMS       int64                       `json:"durationMs"`
	TotalOutputChars int                         `json:"totalOutputChars"`
	Truncated        bool                        `json:"truncated"`
	PTY              bool                        `json:"pty"`
	Resources        *execcontract.ResourceUsage `json:"resources"`
}

// Completion is private routing metadata, never part of the model tool schema.
// ActionID binds the result to the durable initiating tool call, including when
// several turns use the same root agent. Receivers must not route by agent alone.
type Completion struct {
	Owner  Owner               `json:"owner"`
	Result execcontract.Result `json:"result"`
}

type Receiver interface {
	ReceiveProcessCompletion(context.Context, Completion) error
}

func ProcessID(owner Owner) string {
	b, _ := json.Marshal(owner)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
