package release

import (
	"runtime"
	"runtime/debug"

	common "github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/config"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

// Set only by the linker; local builds obtain VCS metadata from Go.
var BuildVersion = "dev"
var ReleaseURL string
var BuildCommit string
var BuildTime string

func BuildInfo() control.BuildInformation {
	b := control.BuildInformation{Version: BuildVersion, ConfigVersion: config.Version, Commit: BuildCommit, BuiltAt: BuildTime, Schema: common.CurrentSchemaVersion(), GoVersion: runtime.Version(), PromptRevision: prompt.Defaults().Revision()}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if b.Commit == "" && s.Key == "vcs.revision" {
				b.Commit = s.Value
			}
			if b.BuiltAt == "" && s.Key == "vcs.time" {
				b.BuiltAt = s.Value
			}
		}
	}
	return b
}
