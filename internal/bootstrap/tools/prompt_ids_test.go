package tools_test

import (
	"context"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/identity"
	mailboxtools "github.com/dearsprout/sprout/internal/features/mailbox/tools"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	processtools "github.com/dearsprout/sprout/internal/features/process/tools"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	"github.com/dearsprout/sprout/internal/features/skins"
	"github.com/dearsprout/sprout/internal/features/stickers"
	voicetools "github.com/dearsprout/sprout/internal/features/voice/tools"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Registration only. No handler may invoke a provider or access a real instance.
type promptPorts struct {
	voiceToolPorts
	identity.MediaService
	mailboxtools.Reader
	setuptools.Instance
	processtools.LogReader
	voicetools.Caller
}

func TestToolPromptIDs(t *testing.T) {
	s, _ := sqltest.Database(t)
	docs := identity.NewDocuments(t.TempDir())
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), docs)
	sqltest.Require(t, err)
	defer files.Close()
	p := promptPorts{}
	search := web.SearchFunc(func(context.Context, web.Query) (web.Response, error) { panic("unexpected search") })
	r := tools.New(s, nil, search, docs, voiceBrowser{}, p,
		tools.WithWorkspaceFiles(files), tools.WithWatchers(&watchers.Service{}), tools.WithProcessControls(p), tools.WithImageGenerator(p), tools.WithVideoGenerator(p),
		tools.WithSetup(&setuptools.Service{}), tools.WithInstance(p), tools.WithServiceLogs(p), tools.WithDeviceActions(p, nil),
		tools.WithMailbox(p, func(string, string, string) bool { panic("unexpected mail check") }),
		tools.WithAvatarAssets(p), tools.WithSkins(&skins.Service{}), tools.WithStickers(&stickers.Service{}),
		tools.WithPublicReader(func(context.Context, string) (publicweb.Page, error) { panic("unexpected fetch") }))
	// Include both cron.create descriptions. Public research adds a parameter
	// and has a distinct, complete instruction block.
	ids := map[string]string{}
	idFor := func(name string) string {
		return "tools/" + strings.NewReplacer(".", "-", "_", "-").Replace(name)
	}
	for _, reg := range []*tools.Registry{r, tools.New(nil, nil, nil, nil, nil, nil)} {
		for _, name := range reg.Entries.Names() {
			e := reg.Entries.Get(name)
			want := idFor(name)
			if name == "cron.create" && reg == r {
				want = "schedules/cron-create-public"
			}
			if e.PromptID != want {
				t.Errorf("%s uses %q, want %q", name, e.PromptID, want)
			}
			if other := ids[want]; other != "" && other != name {
				t.Errorf("%s and %s share %s", other, name, want)
			}
			ids[want] = name
		}
	}
	// These tools are offered directly by their roles outside the shared registry.
	for _, name := range []string{
		"activity_monitor.do_nothing", "activity_monitor.set_activity_thread_subtitle",
		"app_builder.audit", "app_builder.exit", "app_builder.finalize_plan",
		"feed.finalize_post", "feed.finish_step", "feed.read_file", "feed.search_coverage",
		"feed.update_draft", "feed.update_report", "feed.write_file", "voice.delegate",
	} {
		ids[idFor(name)] = name
	}
	for _, block := range prompt.Defaults().List() {
		if strings.HasPrefix(block.ID, "tools/") && ids[block.ID] == "" {
			t.Errorf("%s has no matching tool", block.ID)
		}
		delete(ids, block.ID)
	}
	for id, name := range ids {
		t.Errorf("missing prompt %q for %s", id, name)
	}
}
