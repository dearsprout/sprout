package policies

import (
	"context"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/apps/builder"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	connectorstools "github.com/dearsprout/sprout/internal/features/connectors/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	mailboxtools "github.com/dearsprout/sprout/internal/features/mailbox/tools"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	processtools "github.com/dearsprout/sprout/internal/features/process/tools"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type displayBrowser struct{ browserdata.Browser }

func (displayBrowser) Available() bool { return true }

// Include disabled providers in historical activity projections. Only value
// metadata survives this assembly, never a handler or a live connection.
type displayPorts struct {
	setuptools.Instance
	connectorstools.Connectors
	identity.MediaService
	mailboxtools.Reader
	artifactstools.ImageGenerator
	artifactstools.VideoGenerator
	processtools.ProcessControls
	processtools.LogReader
}

func (displayPorts) Callable() bool                           { return true }
func (displayPorts) HasDeviceConnectors(context.Context) bool { return true }
func (displayPorts) VideoAvailable(context.Context) bool      { return true }
func (displayPorts) ImageProtocol(context.Context) string     { return "image_generation" }
func displayRegistry() *tools.Registry {
	ports := displayPorts{}
	return tools.New(&sqlite.Store{}, nil, web.SearchFunc(func(context.Context, web.Query) (web.Response, error) { panic("no search") }), &identity.Documents{}, displayBrowser{}, ports, tools.WithWatchers(&watchers.Service{}), tools.WithProcessControls(ports), tools.WithInstance(ports), tools.WithSetup(&setuptools.Service{}), tools.WithServiceLogs(ports), tools.WithMailbox(ports, func(string, string, string) bool { panic("no mail") }), tools.WithAvatarAssets(ports), tools.WithImageGenerator(ports), tools.WithVideoGenerator(ports), tools.WithPublicReader(func(context.Context, string) (publicweb.Page, error) { panic("no read") }), tools.WithWorkspaceFiles(&fileexec.Service{}))
}

func toolDisplays() tooldata.Displays {
	r := displayRegistry()
	out := builder.Displays()
	for _, n := range r.Entries.Names() {
		e := r.Entries.Get(n)
		if prior, ok := out[n]; ok && prior != e.Display {
			panic("inconsistent display: " + n)
		}
		out[n] = e.Display
	}
	return out
}
