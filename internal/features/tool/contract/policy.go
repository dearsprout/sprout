// Package contract describes the policy and display of a registered tool.
// It contains no handlers, registry or instance state.
package contract

import (
	"strings"
	"time"
)

// Scope applies after installation, provider and work-specific checks.
type Scope uint8

const (
	Root   Scope = iota + 1 // non-delegated work
	Shared                  // root and general delegates
	Coordinator
	Foreground
	Installed
	BrowserWindow
	BrowserPage
	Report
	Research
	AppResearch // also available in app tasks
	UserDevice  // interactive chat or a saved private task
	UserCommand // command execution and owned process control
)

type Visibility uint8

const (
	Deferred Visibility = iota + 1
	Interactive
	Always
)

type Mode string

const (
	Serial   Mode = "serial"
	Parallel Mode = "parallel"
	Change   Mode = "change"
)

type Provider uint8

const (
	Image Provider = iota + 1
	Video
	Avatar
)

type Style uint8

const (
	Plain Style = iota + 1
	Read
	ReadResource
	Write
	Edit
	Command
	Search
	WebSearch
	Open
	Find
	Act
	Tabs
	Skill
	Load
	Commands
	Connect
	Accounts
	Invoke
	Card
	CardContent
	Dispatch
	Resume
	Audit
)

type Displays map[string]Display

type Display struct {
	HideActivity              bool `json:",omitempty"`
	Style                     Style
	Title, Progress, Activity string
}

func (d Display) Hidden() Display { d.HideActivity = true; return d }

func Show(style Style, title, progress, activity string) Display {
	return Display{Style: style, Title: title, Progress: progress, Activity: activity}
}

const (
	Generic    = "正在使用工具"
	NoActivity = "-"
	Standard   = 30 * time.Second
)

// ApprovalBinding identifies the evidence checked again immediately before dispatch.
// Screen-only entries use the registration's separate UI-only check.
type ApprovalBinding uint8

const (
	SetupBinding ApprovalBinding = iota + 1
	WatcherBinding
	CommandBinding
	ConnectorBinding
)

// Receipt determines how a tool result enters the transcript and recovery log.
type Receipt uint8

const (
	TrustedReceipt Receipt = iota + 1
	QuickReplies
	BrowserSummary
	PageReceipt // browser summary plus the consumed approval, if any
)

type Policy struct {
	Binding         ApprovalBinding
	Receipt         Receipt
	ConnectorLookup bool
	ExternalTimeout time.Duration
	Mode            Mode
	Scope           Scope
	Visibility      Visibility
	Timeout         time.Duration
	Display         Display
	Provider        Provider
}

func Use(mode Mode, scope Scope, visibility Visibility, timeout time.Duration, display Display) Policy {
	return Policy{Mode: mode, Scope: scope, Visibility: visibility, Timeout: timeout, Display: display}
}

func (p Policy) WithBinding(b ApprovalBinding) Policy { p.Binding = b; return p }
func (p Policy) WithReceipt(r Receipt) Policy         { p.Receipt = r; return p }
func (p Policy) ForConnectorLookup() Policy           { p.ConnectorLookup = true; return p }
func (p Policy) BoundReadTool() bool                  { return p.ConnectorLookup || p.Binding == ConnectorBinding }

func (p Policy) RuntimeTimeout(runtime string) time.Duration {
	if runtime != "" && runtime != "builtin" {
		return max(p.Timeout, p.ExternalTimeout)
	}
	return p.Timeout
}

func (p Policy) Needs(provider Provider) Policy { p.Provider = provider; return p }

func (p Policy) Namespace(name string) string {
	if prefix, action, ok := strings.Cut(name, "."); ok && action != "" {
		return prefix
	}
	return ""
}
func (p Policy) Resident(interactive bool) bool {
	return p.Visibility == Always || interactive && p.Visibility == Interactive
}
func (p Policy) ForegroundOnly() bool {
	return p.Scope == Foreground || p.Scope == Installed || p.Scope == BrowserWindow || p.Scope == BrowserPage
}
func (p Policy) Valid(name string) bool {
	d := p.Display
	return name != "" && p.Namespace(name) != "" && (p.Mode == Change || p.Mode == Serial || p.Mode == Parallel) &&
		p.Scope >= Root && p.Scope <= UserCommand && p.Visibility >= Deferred && p.Visibility <= Always && p.Timeout > 0 &&
		d.Style >= Plain && d.Style <= Audit && d.Title != "" && d.Progress != "" && d.Activity != ""
}
