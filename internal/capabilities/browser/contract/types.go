// Package contract manages session-owned, short-lived assistant browser windows.
package contract

import "github.com/dearsprout/sprout/internal/shared/network"

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/dom"
	"github.com/dearsprout/sprout/internal/shared/media"
	"time"
)

var (
	ErrConditionNotMet    = errors.New("condition_not_met")
	ErrUnavailable        = errors.New("browser unavailable")
	ErrNetworkUnavailable = errors.New("browser network validation temporarily unavailable")
	ErrPreviewUnavailable = errors.New("browser preview temporarily unavailable")
	ErrBlocked            = network.ErrBlocked
	ErrInvalid            = errors.New("invalid browser action")
	ErrStale              = errors.New("page reference is stale")
	ErrStaleFocus         = errors.New("editable focus is stale")
	ErrBusy               = errors.New("browser is performing another action")
	ErrControl            = errors.New("browser is controlled by another operator")
	ErrCapacity           = errors.New("browser window capacity reached")
	ErrHistory            = errors.New("no page in that direction")
	ErrWindowEnded        = errors.New("browser window has ended")
	ErrOutcomeUnknown     = errors.New("browser input may have been applied")
	ErrDuplicateInput     = errors.New("browser input was already admitted")
)

type Launcher interface {
	Launch(context.Context) (Engine, error)
}

// EngineLifecycle reports permanent loss of the process or its control pipe.
type EngineLifecycle interface {
	Disconnected() <-chan struct{}
}

type Engine interface {
	// A read deadline after a checked document commit returns only URL and
	// Loading alongside context.DeadlineExceeded. Other failures return no page.
	Navigate(context.Context, string) (Page, error)
	Inspect(context.Context) (Page, error)
	// Input errors after possible dispatch must include ErrOutcomeUnknown.
	Click(context.Context, string) (Page, error)
	Type(context.Context, string, string) (Page, error)
	Screenshot(context.Context) ([]byte, error)
	ResetReferences()
	// An empty origin restores ordinary manual navigation.
	SetApprovedOrigin(context.Context, string) error
	CurrentURL(context.Context) (string, error)
	Close()
}

// ManualEngine exposes only human input on the same sandboxed browser tab.
type ManualEngine interface {
	CaptureManualFrame(context.Context) (ManualFrame, error)
	ApplyManualInput(context.Context, ManualFrame, ManualInput) (Page, error)
	NavigateHistory(context.Context, string) (Page, error)
}

type ManualFrame struct {
	PNG           []byte
	Anchor        string
	Width, Height int
}

type ManualInput struct {
	Kind                 string
	X, Y, DeltaX, DeltaY int
}

type Page struct {
	Loading         bool              `json:"loading,omitempty"`
	Details         map[string]any    `json:"element,omitempty"`
	Screenshot      *media.ModelImage `json:"-"`
	ScreenshotError string            `json:"screenshotError,omitempty"`
	URL             string            `json:"url"`
	Title           string            `json:"title"`
	Text            string            `json:"text"`
	Elements        []Element         `json:"elements"`
	Truncated       bool              `json:"truncated"`
}

type Element struct {
	Href     string `json:"href,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	Index    int    `json:"index,omitempty"`
	Ref      string `json:"ref"`
	Role     string `json:"role"`
	Name     string `json:"name"`
}

type Status string

const (
	Starting       Status = "starting"
	Ready          Status = "ready"
	Running        Status = "running"
	WaitingForUser Status = "waiting_for_user"
	Closed         Status = "closed"
	Failed         Status = "failed"
	Interrupted    Status = "interrupted"
)

type Controller string

const (
	Assistant Controller = "assistant"
	User      Controller = "user"
	None      Controller = "none"
)

type Run struct {
	AwaitingInput    bool       `json:"-"`
	PreviewAvailable bool       `json:"previewAvailable"`
	ID               string     `json:"id"`
	SessionID        string     `json:"sessionId"`
	WorkID           string     `json:"workId,omitempty"`
	WorkStatus       string     `json:"workStatus,omitempty"`
	Runtime          string     `json:"runtime,omitempty"`
	DeviceID         string     `json:"deviceId,omitempty"`
	Status           Status     `json:"status"`
	Controller       Controller `json:"controller"`
	Title            string     `json:"title"`
	URL              string     `json:"url,omitempty"`
	Reason           string     `json:"reason,omitempty"`
	Revision         int64      `json:"revision"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
	ExpiresAt        time.Time  `json:"expiresAt"`
}

type Snapshot struct {
	Run
	Tabs         []Tab  `json:"tabs,omitempty"`
	Provider     string `json:"provider,omitempty"`
	WindowID     string `json:"windowId,omitempty"`
	Availability string `json:"availability,omitempty"`
	DeviceLease  string `json:"deviceLease,omitempty"`
	// OpeningURL is the full address a device window starts at. Records keep only the stripped URL.
	OpeningURL     string       `json:"openingUrl,omitempty"`
	LeaseExpiresAt *time.Time   `json:"leaseExpiresAt,omitempty"`
	StreamModes    []StreamMode `json:"streamModes,omitempty"`
	FocusedInput   bool         `json:"focusedInput,omitempty"`
	AllowedActions []string     `json:"allowedActions"`
}

type List struct {
	Available bool       `json:"available"`
	CanCreate bool       `json:"canCreate"`
	Runs      []Snapshot `json:"runs"`
}

type Result struct {
	Run    Snapshot `json:"run"`
	Page   *Page    `json:"page,omitempty"`
	Notice string   `json:"notice,omitempty"`
}

type Action struct {
	ApprovedTarget *dom.PreparedTarget `json:"-"`
	LinkRef        string              `json:"-"`
	Observation    *Observation        `json:"-"`
	// Step is the model-facing reference action. HTTP human input uses the fields
	// below; it cannot opt into the assistant execution path.
	Step             *Step    `json:"-"`
	Look             string   `json:"look,omitempty"`
	Within           string   `json:"within,omitempty"`
	Ground           Grounder `json:"-"`
	TabID            string   `json:"tabId,omitempty"`
	OrdinaryOnly     bool     `json:"-"`
	Kind             string   `json:"kind"`
	Revision         int64    `json:"revision,omitempty"`
	URL              string   `json:"url,omitempty"`
	Ref              string   `json:"ref,omitempty"`
	Text             string   `json:"text,omitempty"`
	FrameID          string   `json:"frameId,omitempty"`
	X                *int     `json:"x,omitempty"`
	Y                *int     `json:"y,omitempty"`
	DeltaX           int      `json:"deltaX,omitempty"`
	DeltaY           int      `json:"deltaY,omitempty"`
	ApprovedOrigin   string   `json:"-"`
	ExpectedRevision int64    `json:"-"`
	DispatchID       string   `json:"-"`
}

type Preview struct {
	PNG           []byte
	FrameID       string
	Width, Height int
}

type Store interface {
	BrowserChatCompletion(context.Context, string, string) (time.Time, error)
	BrowserRuns(context.Context, string) ([]Run, error)
	BrowserRun(context.Context, string, string) (Run, error)
	CreateBrowserRun(context.Context, Run) (Run, error)
	UpdateBrowserRun(context.Context, Run) (Run, error)
	InterruptBrowserRuns(context.Context) error
}
