// Package device coordinates explicitly authorized browser commands on an
// authenticated native client. The transport and client enforce authentication,
// foreground control, and the scope of the local user's approval.
package device

import (
	"errors"
	"github.com/dearsprout/sprout/internal/shared/network"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid        = errors.New("invalid device browser request")
	ErrUnavailable    = errors.New("device browser unavailable")
	ErrLease          = errors.New("device browser lease is unavailable")
	ErrUnsupported    = errors.New("device browser action is unsupported")
	ErrBlocked        = errors.New("device browser action is outside its approved scope")
	ErrStale          = errors.New("device browser reference is stale")
	ErrBusy           = errors.New("device browser is busy")
	ErrCapacity       = errors.New("device browser capacity reached")
	ErrConflict       = errors.New("device browser request conflicts with a prior request")
	ErrRejected       = errors.New("device browser rejected the command before applying it")
	ErrOutcomeUnknown = errors.New("device browser command may have been applied")
)

const (
	LeaseLifetime   = 5 * time.Minute
	CommandLifetime = 12 * time.Second
	retryLifetime   = 2 * time.Minute
	maxConnections  = 16
	maxLeases       = 64
	maxActions      = 64

	maxURLBytes   = 2048
	maxInputBytes = 4096
	maxPageBytes  = 8192
	maxLabelBytes = 256
	maxElements   = 32
)

type Kind string

const (
	Observe  Kind = "observe"
	Navigate Kind = "navigate"
	Click    Kind = "click"
	Type     Kind = "type"
)

func (kind Kind) valid() bool {
	switch kind {
	case Observe, Navigate, Click, Type:
		return true
	default:
		return false
	}
}

type Status string

const (
	Applied        Status = "applied"
	Rejected       Status = "rejected"
	OutcomeUnknown Status = "outcome_unknown"
)

// Scope binds the local window to one Sprout run and session.
type Scope struct {
	SessionID string `json:"sessionId"`
	RunID     string `json:"runId"`
	WindowID  string `json:"windowId"`
}

func (s Scope) valid() bool {
	return validID(s.SessionID) && validID(s.RunID) && validID(s.WindowID)
}

type Lease struct {
	ID string `json:"id"`
	Scope
	Origin    string    `json:"origin"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type Arguments struct {
	URL  string `json:"url,omitempty"`
	Ref  string `json:"ref,omitempty"`
	Text string `json:"text,omitempty"`
}

type Request struct {
	ActionID string    `json:"actionId"`
	Kind     Kind      `json:"kind"`
	Args     Arguments `json:"args"`
}

func (r Request) valid() bool {
	if !validID(r.ActionID) {
		return false
	}
	args := r.Args
	switch r.Kind {
	case Observe:
		return args == (Arguments{})
	case Navigate:
		return args.URL != "" && len(args.URL) <= maxURLBytes && args.Ref == "" && args.Text == ""
	case Click:
		return validRef(args.Ref) && args.URL == "" && args.Text == ""
	case Type:
		return validRef(args.Ref) && args.URL == "" && args.Text != "" && validText(args.Text, maxInputBytes)
	default:
		return false
	}
}

type Command struct {
	Request
	LeaseID string `json:"leaseId"`
	Scope
	Revision uint64    `json:"revision"`
	Deadline time.Time `json:"deadline"`
}

type Ack struct {
	ActionID string `json:"actionId"`
	LeaseID  string `json:"leaseId"`
	Scope
	Revision uint64    `json:"revision"`
	Status   Status    `json:"status"`
	Snapshot *Snapshot `json:"snapshot,omitempty"`
}

type Result struct {
	Status   Status    `json:"status"`
	Snapshot *Snapshot `json:"snapshot,omitempty"`
}

// Snapshot contains the visible page and its current actionable elements.
// Clients omit input values, hidden DOM, page credentials and browser state.
type Snapshot struct {
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Elements  []Element `json:"elements"`
	Truncated bool      `json:"truncated"`
}

type Element struct {
	Ref  string `json:"ref"`
	Role string `json:"role"`
	Name string `json:"name"`
}

func validID(value string) bool {
	return strings.TrimSpace(value) != "" && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= 128 && !strings.ContainsFunc(value, unicode.IsControl)
}

func validText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) &&
		!strings.ContainsFunc(value, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		})
}

func validRef(value string) bool {
	return len(value) > 0 && len(value) <= 128 && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '-' || r == '_' || r == '.' || r == ':')
	})
}

// urlOrigin rejects ambiguous and device-local host names. DNS and navigation
// checks at execution time belong to the device's browser.
func urlOrigin(raw string) (*url.URL, string) {
	if len(raw) > maxURLBytes || !utf8.ValidString(raw) || strings.ContainsRune(raw, '\\') ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return nil, ""
	}
	origin := network.Origin(raw)
	parsed, err := url.Parse(raw)
	if err != nil || origin == "" {
		return nil, ""
	}
	host := strings.Split(strings.TrimSuffix(strings.ToLower(parsed.Hostname()), "."), ".")
	if len(host) < 2 {
		return nil, ""
	}
	// Require DNS names with a final label starting with an ASCII letter. This excludes
	// alternate IP address spellings that some browser URL parsers accept.
	top := host[len(host)-1]
	if len(top) == 0 || top[0] < 'a' || top[0] > 'z' {
		return nil, ""
	}
	switch top {
	case "localhost", "local", "lan", "home", "internal", "onion":
		return nil, ""
	}
	for _, label := range host {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return nil, ""
		}
	}
	return parsed, origin
}

func approvedOrigin(raw string) string {
	parsed, origin := urlOrigin(raw)
	if parsed == nil || parsed.EscapedPath() != "" && parsed.EscapedPath() != "/" ||
		parsed.ForceQuery || parsed.RawQuery != "" || strings.ContainsRune(raw, '#') {
		return ""
	}
	return origin
}

func checkedSnapshot(snapshot *Snapshot, origin string) (*Snapshot, error) {
	if snapshot == nil {
		return nil, nil
	}
	pageURL, pageOrigin := urlOrigin(snapshot.URL)
	if pageURL == nil || pageOrigin != origin {
		return nil, ErrBlocked
	}
	if !validText(snapshot.Title, maxLabelBytes) || !validText(snapshot.Text, maxPageBytes) ||
		len(snapshot.Elements) > maxElements {
		return nil, ErrInvalid
	}
	clean := *snapshot
	pageURL.RawQuery = ""
	pageURL.ForceQuery = false
	pageURL.Fragment = ""
	pageURL.RawFragment = ""
	clean.URL = pageURL.String()
	clean.Elements = make([]Element, 0, len(snapshot.Elements))
	seen := make(map[string]bool, len(snapshot.Elements))
	for _, element := range snapshot.Elements {
		if !validRef(element.Ref) || seen[element.Ref] ||
			len(element.Role) > 32 || !validRef(element.Role) || !validText(element.Name, maxLabelBytes) {
			return nil, ErrInvalid
		}
		seen[element.Ref] = true
		clean.Elements = append(clean.Elements, element)
	}
	return &clean, nil
}
