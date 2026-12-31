// Package control describes the small part of instance management exposed to CLI clients.
package control

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	updates "github.com/dearsprout/sprout/internal/features/updates/contract"
)

var ErrStopped = errors.New("sprout is stopped")

type Status struct {
	DirectAuth bool      `json:"directAuth,omitempty"`
	Managed    bool      `json:"managed"`
	Version    string    `json:"version"`
	Commit     string    `json:"commit"`
	Schema     int       `json:"schema"`
	StartedAt  time.Time `json:"startedAt"`
	Name       string    `json:"name"`
	PID        int       `json:"pid"`
	Ready      bool      `json:"ready"`
	URL        string    `json:"url"`
	HTTPSURL   string    `json:"httpsUrl,omitempty"`
}

type HTTPSResult struct {
	setup.HTTPSStatus
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

type BuildInformation struct {
	ConfigVersion  int    `json:"configVersion"`
	Version        string `json:"version"`
	Commit         string `json:"commit"`
	BuiltAt        string `json:"builtAt"`
	Schema         int    `json:"schema"`
	GoVersion      string `json:"goVersion"`
	PromptRevision string `json:"promptRevision"`
}

type Diagnostic struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type Defaults struct {
	Commands map[string]map[string]string
	CLI      map[string]string
}
type AutostartStatus struct {
	Enabled bool   `json:"enabled"`
	Running bool   `json:"running"`
	Manager string `json:"manager"`
}
type UpdateOptions struct {
	Progress                func(string)
	Check, NoStart          bool
	Version, URL, Operation string
}
type Instance struct {
	Executable                                                                       string
	Autostart                                                                        func(context.Context, string, bool) (AutostartStatus, error)
	InitListen                                                                       func(string) error
	Update                                                                           func(context.Context, UpdateOptions) (updates.UpdateStatus, error)
	HTTPS                                                                            func(context.Context, string) (HTTPSResult, error)
	GenerateAccessToken                                                              func(rotate bool) (string, error)
	Home, ConfigPath, CacheRoot, CacheDir, AssistantHome, WorkspaceDir, DatabasePath string
	Overrides                                                                        map[string]string
	Run                                                                              func(context.Context, *slog.Logger) error
	Diagnose                                                                         func(context.Context, bool) ([]Diagnostic, error)
	Migrate                                                                          func(context.Context) error
}
type Host struct {
	Preflight    func(context.Context, string, string) error
	StartManaged func(context.Context, string) (bool, error)
	LogFile      string
	Load         func(string, string, map[string]string) (Instance, error)
	Defaults     func(string, string) (Defaults, error)
	Probe        func(context.Context, string) (Status, error)
	Stop         func(context.Context, string) error
	StopLocked   func(context.Context, string) error
	LockStartup  func(context.Context, string) (func(), error)
	Active       func(string) (bool, error)
	OpenLog      func(string) (*os.File, error)
	BuildInfo    func() BuildInformation
}
