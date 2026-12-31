package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/connector"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	documentread "github.com/dearsprout/sprout/internal/adapters/document/read"
	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	"github.com/dearsprout/sprout/internal/adapters/exec/resources"
	snapshots "github.com/dearsprout/sprout/internal/adapters/exec/snapshots"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/notification"
	"github.com/dearsprout/sprout/internal/adapters/publicweb"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"github.com/dearsprout/sprout/internal/adapters/servicelogs"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/background"
	localhttps "github.com/dearsprout/sprout/internal/bootstrap/https"
	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/features/apps/builder"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/apps/dynamic"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	appPreview "github.com/dearsprout/sprout/internal/features/apps/preview"
	assistant "github.com/dearsprout/sprout/internal/features/assistant"
	"github.com/dearsprout/sprout/internal/features/feed"
	"github.com/dearsprout/sprout/internal/features/identity"
	"github.com/dearsprout/sprout/internal/features/mailbox"
	"github.com/dearsprout/sprout/internal/features/memory"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	"github.com/dearsprout/sprout/internal/features/notifications"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	"github.com/dearsprout/sprout/internal/features/skins"
	"github.com/dearsprout/sprout/internal/features/stickers"
	productvoice "github.com/dearsprout/sprout/internal/features/voice"
	voicecatalog "github.com/dearsprout/sprout/internal/features/voice/catalog"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security"
	"github.com/dearsprout/sprout/internal/security/approval"
	harnesssecurity "github.com/dearsprout/sprout/internal/security/material"
	securitycontract "github.com/dearsprout/sprout/internal/security/review"
	pages "github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"github.com/dearsprout/sprout/internal/shared/webassets"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

// A generation owns resources until reset or shutdown. Cleanup is registered
// as each resource opens, so a partial start unwinds in the same reverse order.
type generation struct {
	updates       *update.Service
	https         setuptools.HTTPS
	cfg           settings.Options
	log           *slog.Logger
	closeSteps    []func()
	prompts       *prompt.Catalog
	client        *llm.Client
	observe       llm.Observer
	providers     map[string]*settings.MeteredProvider
	store         *sqlitepkg.Store
	judge         *security.Service
	screenPublic  func(context.Context, string, map[string]string) error
	reader        func(context.Context, string) (pages.Page, error)
	launcher      browsercontract.Launcher
	exporter      server.DocumentExporter
	authorizer    *approval.Dispatcher[workdata.Work, agent.Checkpoint]
	browser       *browser.Manager
	assets        fs.FS
	live          settings.LiveModels
	settings      *modelsettings.Service
	setup         *setuptools.Service
	skills        *skills.Catalog
	skins         *skins.Service
	stickers      *stickers.Service
	documents     *identity.Documents
	userHome      string
	files         *fileexec.Service
	voices        *voicecatalog.Voices
	calls         *realtime.Manager
	incoming      *productvoice.IncomingCalls
	connectors    *connector.Catalog
	mailbox       *mailbox.Service
	sync          *background.ConnectorSync
	avatars       *identity.Assets
	execAvailable bool
	watchers      *watchers.Service
	registry      *toolspkg.Registry
	previews      *appPreview.Service
	rt            *assistant.Runtime
	wire          feed.WireService
	push          notifications.Provider
	webPush       *notification.WebPush
}

func (g *generation) onClose(fn func()) { g.closeSteps = append(g.closeSteps, fn) }
func (g *generation) close() {
	for i := len(g.closeSteps) - 1; i >= 0; i-- {
		g.closeSteps[i]()
	}
}

func runGeneration(ctx context.Context, base *settings.Options, log *slog.Logger, address string, https *localhttps.Server, ready func(http.Handler)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := &generation{cfg: *base, log: log, https: https}
	defer g.close()
	if err := settings.EnsureAssistantHome(g.cfg.Config); err != nil {
		return err
	}
	if err := service.EnsureHome(g.cfg.CacheDir()); err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	if err := g.openStorage(ctx); err != nil {
		return err
	}
	if err := g.openModels(); err != nil {
		return err
	}
	if err := g.configureBrowser(ctx, cancel); err != nil {
		return err
	}
	if err := g.publishModels(ctx, base); err != nil {
		return err
	}
	if err := g.openWorkspace(ctx); err != nil {
		return err
	}
	g.configureVoice(ctx)
	g.configureNotifications()
	g.incoming = &productvoice.IncomingCalls{Store: g.store, Calls: g.calls, Push: g.push}
	if err := g.configureConnectors(ctx); err != nil {
		return err
	}
	https.Attach(g.live.SaveHTTPS)
	g.onClose(func() { https.Attach(nil) })
	if err := g.configureAssistant(ctx); err != nil {
		return err
	}
	handler := g.handler(address)
	if g.cfg.Maintenance != nil {
		g.cfg.Maintenance.Current.Store(g.updates)
		g.onClose(func() { g.cfg.Maintenance.Current.CompareAndSwap(g.updates, nil) })
	}
	staging := g.cfg.Maintenance != nil && g.cfg.Maintenance.Staging.Load()
	if staging {
		ready(handler)
		if err := update.WaitForCommit(ctx, g.cfg.Home); err != nil {
			return err
		}
		g.cfg.Maintenance.Staging.Store(false)
	}
	if result := update.Read(g.cfg.Home).LastResult; result != nil {
		if err := g.store.RecordUpdateResult(ctx, result.ID, result); err != nil {
			return err
		}
	}
	workers := g.startWorkers(ctx)
	stopCovers := g.startCovers(ctx)
	defer stopCovers()
	if !staging {
		ready(handler)
	}
	log.Info("Sprout is ready", "url", "http://"+address)
	return g.wait(ctx, cancel, workers)
}

func (g *generation) openModels() error {
	cfg := g.cfg
	promptCatalog, err := prompt.Open(filepath.Join(cfg.Home, "overrides", "prompts"))
	if err != nil {
		return fmt.Errorf("load prompt overrides: %w", err)
	}

	client, providers, err := settings.TextClient(cfg)
	if err != nil {
		return err
	}

	g.prompts, g.client, g.providers = promptCatalog, client, providers
	return nil
}

func (g *generation) openStorage(ctx context.Context) error {
	cfg := g.cfg
	initCtx, finishInit := context.WithTimeout(ctx, 25*time.Second)
	defer finishInit()
	store, err := openDB(initCtx, cfg)
	if err != nil {
		return err
	}
	g.onClose(func() { store.Close() })
	if err = store.Migrate(ctx); err != nil {
		return err
	}

	g.store = store
	return nil
}

func (g *generation) configureBrowser(ctx context.Context, cancel context.CancelFunc) error {
	cfg, store, log, promptCatalog, client := g.cfg, g.store, g.log, g.prompts, g.client
	auditLog, auditClose, err := settings.OpenSecurityAudit(cfg)
	if err != nil {
		return err
	}
	g.onClose(auditClose)
	observe := modelsettings.UsageObserver(store, log)
	g.observe = observe
	client.SetObserver(observe)
	judge, approvalReviewers, err := settings.SecurityServices(cfg, auditLog, productsecurity.Policies{Catalog: promptCatalog}, store, observe, client)
	if err != nil {
		return err
	}
	screenPublic := func(ctx context.Context, url string, headers map[string]string) error {
		return securitycontract.RequirePass(judge.ReviewOutbound(ctx, securitycontract.OutboundInput{URL: url, Headers: headers}))
	}
	publicReader, err := publicweb.NewReader(cfg.Route, screenPublic)
	if err != nil {
		return err
	}

	initCtx, finishInit := context.WithTimeout(ctx, 25*time.Second)
	defer finishInit()
	publicReader = productsecurity.Reader(judge, publicReader)
	store.SetPublicReader(publicReader)
	if err := store.ConfigureFeedSystem(initCtx, cfg.FeedSystem); err != nil {
		return fmt.Errorf("configure Feed system schedule: %w", err)
	}
	launcher, artifactPDF := browserServices(ctx, cfg, judge)
	browserSnapshots, err := snapshots.NewFileSnapshots(store, cfg.AssistantHome())
	if err != nil {
		return fmt.Errorf("open browser snapshots: %w", err)
	}
	g.onClose(func() { browserSnapshots.Close() })
	if err = browserSnapshots.Collect(initCtx); err != nil {
		return fmt.Errorf("collect browser snapshots: %w", err)
	}
	websiteCatalog, err := productsecurity.DefaultWebsites()
	if err == nil {
		err = approval.ValidateWebsiteCatalog(websiteCatalog)
	}
	if err == nil {
		err = store.ConfigureWebsiteDefaults(initCtx, websiteCatalog, cfg.Security.Approval.WebsiteDefaults.Enabled, approval.MatchWebsiteDefault)
	}
	if err != nil {
		return fmt.Errorf("configure website defaults: %w", err)
	}
	authorizer := approval.NewConfiguredDispatcher(store, approvalReviewers, cfg.Security.Approval)
	authorizer.SetAuditLogger(auditLog)
	browserManager := browser.New(ctx, store, launcher, browser.WithSnapshots(browserSnapshots), browser.WithNavigationAuthorizer(authorizer))
	err = browserManager.Recover(initCtx)
	if err != nil {
		return fmt.Errorf("recover browser runs: %w", err)
	}
	g.onClose(func() {
		cancel()
		browserManager.Wait()
		launcher.WaitInstall()
	})

	g.judge, g.screenPublic, g.reader = judge, screenPublic, publicReader
	g.launcher, g.authorizer, g.browser = launcher, authorizer, browserManager
	g.exporter = artifactPDF
	return nil
}

func (g *generation) publishModels(ctx context.Context, base *settings.Options) error {
	cfg, store, log, promptCatalog, client := g.cfg, g.store, g.log, g.prompts, g.client
	judge, screenPublic, providers := g.judge, g.screenPublic, g.providers
	assets, err := webassets.Files()
	if err != nil {
		return fmt.Errorf("open WebUI assets: %w", err)
	}
	if err := os.MkdirAll(cfg.WorkspaceDir, 0700); err != nil {
		return err
	}
	initial, err := settings.BuildModelRoutes(cfg)
	if err != nil {
		return err
	}
	initial.Local = speech.NewLocal(cfg.Home, cfg.Route)
	g.onClose(initial.Local.Close)
	initial.AssistantName = g.assistantName
	// A vendor can retire a model at any time. Only its roles fail then,
	// while the service and its settings stay reachable.
	if err = initial.Discover(ctx); err != nil {
		log.Warn("runtime roles need attention", telemetry.FailureAt("roles.check", err))
	}
	availability, err := modelsettings.OpenAvailability(ctx, store, initial.AvailabilityConfig(), settings.FileStamp(cfg.ConfigPath))
	if err != nil {
		return fmt.Errorf("load model availability: %w", err)
	}
	initial.Bind(availability, providers)
	catalogues, stopExtensions, err := settings.LoadExtensions(ctx, initial, promptCatalog, judge, log, settings.SearchDeps{Store: store, Send: cfg.Route.SearchTransport(screenPublic)})
	if err != nil {
		return fmt.Errorf("load extensions: %w", err)
	}
	g.onClose(stopExtensions)
	// A user-state reset starts another generation of this same service.
	g.onClose(func() { *base = catalogues.Load().Routes.Config })
	live := settings.LiveModels{Availability: availability, Catalogs: catalogues, Client: client, Checks: judge, Observe: g.observe}
	modelSettings := live.ModelService(store)
	store.WorkStore.ModelAvailable = availability.Available
	store.SetAdmissionSnapshot(func() json.RawMessage { return catalogues.Load().Payload })
	skillCatalog := skills.NewLiveCatalog(func() []skills.Skill { return catalogues.Load().Skills }, store)

	initial.SelectLocal()
	g.assets, g.live, g.settings, g.skills = assets, live, modelSettings, skillCatalog
	return nil
}

func (g *generation) assistantName() string {
	profile, err := g.documents.Read()
	if err != nil {
		return ""
	}
	return profile.Name
}

func (g *generation) openWorkspace(ctx context.Context) error {
	cfg, store := g.cfg, g.store
	userHome, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	userHome, err = filepath.EvalSymlinks(userHome)
	if err != nil {
		return err
	}
	identityDocuments := identity.NewDocuments(cfg.AssistantHome())
	fileService, err := fileexec.Open(cfg.AssistantHome(), filepath.Join(cfg.Home, "work"), identityDocuments,
		fileexec.WithUserHome(userHome),
		fileexec.WithDocumentCache(filepath.Join(cfg.CacheDir(), "documents")), fileexec.WithDocumentReader(documentread.Embedded(cfg.CacheDir())))
	if err != nil {
		return fmt.Errorf("open workspace file service: %w", err)
	}
	if _, err := identity.SyncDefaultMedia(fileService); err != nil {
		g.log.WarnContext(ctx, "sync built-in avatar files", telemetry.FailureAt("avatar.sync", err))
	}
	fileContext, stopFiles := context.WithCancel(ctx)
	filesDone := make(chan struct{})
	go func() { defer close(filesDone); fileService.Watch(fileContext) }()
	g.onClose(func() { stopFiles(); <-filesDone; _ = fileService.Close() })

	store.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		notes, err := identityDocuments.ReadContextDocuments()
		return proactivitydata.UserContext{Identity: notes.Identity, Soul: notes.Soul, Memory: notes.Memory}, err
	})

	g.documents, g.files, g.userHome = identityDocuments, fileService, userHome
	return g.openSkins(ctx)
}

func (g *generation) configureVoice(ctx context.Context) {
	cfg, catalogues := g.cfg, g.live.Catalogs
	voices := voicecatalog.NewVoices(cfg.Home)
	voices.SetProviderVoices(func(id, voiceID string) bool {
		routes := catalogues.Load().Routes
		return routes.Config.Models.Call.Provider == id && routes.Call != nil && routes.Call.SupportsVoice(voiceID)
	})
	voiceCalls := realtime.NewRoutedManager(ctx, func() bool { return catalogues.Load().Routes.Call != nil }, func(context.Context) (*realtime.RealtimeProvider, string, error) {
		routes := catalogues.Load().Routes
		return routes.CallWithSpeech(), voices.ActiveVoiceID(routes.Config.Models.Call.Provider), nil
	})

	g.voices, g.calls = voices, voiceCalls
}

func (g *generation) configureConnectors(ctx context.Context) error {
	cfg, store, log, screenPublic, authorizer := g.cfg, g.store, g.log, g.screenPublic, g.authorizer
	catalog, err := connector.LoadCatalog(cfg.Connectors)
	if err != nil {
		return fmt.Errorf("load connectors: %w", err)
	}
	catalog, err = catalog.WithBuiltins(store, cfg.Home, &http.Transport{DialContext: cfg.Route.DialContext, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}, screenPublic, cfg.Route.DialMail)
	if err != nil {
		return fmt.Errorf("load built-in connectors: %w", err)
	}
	ids, scanErr := registry.CLIConnectors(extensions.Connectors, resources.Directory(filepath.Join(cfg.Home, "extensions")))
	if scanErr != nil {
		log.Warn("CLI connector directory unavailable")
	} else {
		catalog, err = catalog.WithCLI(ctx, ids, extensions.Connectors, cfg.Home, cfg.AssistantHome(), hostexec.RunCLI, cfg.Route.InstallTransport())
		if err != nil {
			return fmt.Errorf("load CLI connectors: %w", err)
		}
	}
	catalog.SetMailFiles(g.files)
	authorizer.SetBuiltinConnectorCheck(catalog.IsBuiltin)
	store.SetResearchDefinitions(catalog.ResearchDefinitions)
	syncCtx, cancelSync := context.WithTimeout(ctx, 10*time.Second)
	connectorSync, err := background.ConfigureConnectorSync(syncCtx, store, catalog, cfg.ConnectorSync, log)
	cancelSync()
	if err != nil {
		return fmt.Errorf("configure connector sync: %w", err)
	}
	g.connectors, g.sync = catalog, connectorSync
	g.mailbox = mailbox.New(store, mail.NewAssistantMail(cfg.Home, cfg.Route.DialAssistantMail), func(ctx context.Context, id, text string) error {
		bound, err := g.prompts.CaptureIfAbsent(ctx)
		if err != nil {
			return err
		}
		return securitycontract.RequirePass(g.judge.ReviewExternal(bound, securitycontract.ExternalInput{ID: id, Source: securitycontract.QuotedSource, Text: text}))
	})
	g.mailbox.AssistantName = g.assistantName
	return nil
}

func (g *generation) acceptsImages(id string) bool {
	return g.live.Catalogs.Load().Routes.AcceptsImages(id)
}

func (g *generation) configureAssistant(ctx context.Context) error {
	cfg, store, log, client := g.cfg, g.store, g.log, g.client
	catalogues, live, judge, promptCatalog := g.live.Catalogs, g.live, g.judge, g.prompts
	publicReader, fileService := g.reader, g.files
	skillCatalog, identityDocuments, browserManager, catalog := g.skills, g.documents, g.browser, g.connectors
	localVersion, localBytes := speech.LocalRelease()
	browserInstall, _ := g.launcher.(setuptools.Browser)
	browserConfig, _ := g.launcher.(settings.BrowserSettings)
	voiceCalls, modelSettings, authorizer := g.calls, g.settings, g.authorizer
	acceptsImages := g.acceptsImages
	avatarAssets := identity.NewAssets(cfg.Home)

	g.setup = &setuptools.Service{HTTPS: g.https, Browser: browserInstall, Models: modelSettings, Store: store, Programs: catalog, LocalVersion: localVersion, LocalBytes: localBytes}
	g.updates = live.Updates(cfg, store)
	toolOptions := []toolspkg.Option{toolspkg.WithDeviceActions(g.incoming, g.push), toolspkg.WithSubagentModel(func(context.Context, string) (string, error) {
		return catalogues.Load().Routes.RoleID("background"), nil
	}), toolspkg.WithPublicReader(publicReader),
		toolspkg.WithSetup(g.setup),
		toolspkg.WithInstance(settings.Instance{LiveModels: live, Restarter: service.Restarter{Store: store, Boot: service.ProcessBoot, Launch: service.RestartCommand(cfg.Home, cfg.ConfigPath)}, Browser: browserConfig, Service: g.updates}),
		toolspkg.WithMailbox(g.mailbox, mail.MailboxTextSafe),
		toolspkg.WithServiceLogs(servicelogs.Reader{Home: cfg.Home, AuditDir: cfg.Security.Storage.LogsDir}),
		toolspkg.WithWorkspaceFiles(fileService), toolspkg.WithModelImageInput(acceptsImages)}
	processes, commandHost, closeHost, err := openProcessHost(ctx, store, cfg, g.userHome)
	if err != nil {
		log.WarnContext(ctx, "isolated command host unavailable", telemetry.FailureAt("host.start", err))
	} else {
		g.onClose(closeHost)
		if host, ok := any(commandHost).(proactivitydata.ScriptHost); ok {
			g.watchers = &watchers.Service{Host: host, Store: store}
			store.SetWatcherStop(g.watchers.Stop)
			g.onClose(func() { g.watchers.Stop("", "") })
			toolOptions = append(toolOptions, toolspkg.WithWatchers(g.watchers))
		}
		toolOptions = append(toolOptions, toolspkg.WithProcessControls(processes))
	}
	toolOptions = append(toolOptions, toolspkg.WithImageGenerator(live), toolspkg.WithAvatarAssets(avatarAssets))
	toolOptions = append(toolOptions, toolspkg.WithSkins(g.skins))
	toolOptions = append(toolOptions, toolspkg.WithVideoGenerator(live), toolspkg.WithSpeechGenerator(live))
	search := settings.LiveSearch{Current: catalogues, Judge: judge, Screen: g.screenPublic, Observe: g.observe, Slots: make(chan struct{}, settings.SearchConcurrency)}
	model := harnesssecurity.GuardedModel{Next: client, Guard: judge, Materials: productsecurity.Materials{Policies: productsecurity.Policies{Catalog: promptCatalog}}}
	tools := tool.NewExecutor(tool.NewRegistry(), sqlitepkg.Receipts{Store: store})
	inbox := sqlitepkg.RunInbox{Store: store}
	engine := builtin.NewRunner(builtin.Deps{LLM: model, Models: client, Tools: tools, Log: store, Inbox: inbox})
	entry := live.Entry(engine, store, tools, inbox, model, log)
	g.bindAppCapabilities(entry, search)
	toolOptions = append(toolOptions, toolspkg.WithBrowserGrounding(assistant.VisualObservation(entry)), toolspkg.WithAvatarModel(assistant.ImageObservation(entry, acceptsImages, "avatar")))
	renderer, _ := g.launcher.(stickers.Renderer)
	g.stickers, err = stickers.New(ctx, cfg.Home, store, assistant.ImageObservation(entry, acceptsImages, "sticker"), renderer)
	if err != nil {
		return fmt.Errorf("open sticker library: %w", err)
	}
	g.onClose(func() { _ = g.stickers.Close() })
	toolOptions = append(toolOptions, toolspkg.WithStickers(g.stickers))
	registry := toolspkg.New(store, skillCatalog, search, identityDocuments, browserManager, catalog, toolOptions...)
	store.SetScheduledReadPlan(registry.ApprovalFor)

	blueprints := roles.Blueprints()
	if err := g.configureApps(blueprints); err != nil {
		return err
	}
	rt := assistant.New(entry, store, blueprints, roles.Key, store, skillCatalog, identityDocuments, registry, authorizer)
	rt.SetAgents(func() assistant.Registry { return catalogues.Load().Agents })
	rt.SetSearcher(search)
	rt.SetPromptCatalog(promptCatalog)
	rt.SetDefinitionResolver(live.Resolve)
	if err := store.RecoverOnboarding(ctx); err != nil {
		return fmt.Errorf("recover onboarding: %w", err)
	}
	if err := store.RecoverIncoming(ctx); err != nil {
		return fmt.Errorf("recover incoming calls: %w", err)
	}
	if err := store.RecoverVoiceTranscripts(ctx); err != nil {
		return fmt.Errorf("recover voice transcripts: %w", err)
	}
	store.SessionStopped = func(id string) { voiceCalls.StopSession(id); browserManager.StopSession(id) }
	store.VoiceActive = voiceCalls.Active
	voiceCalls.SetSessionBridge(&productvoice.Service{
		Store: store, Documents: identityDocuments, Prompts: promptCatalog,
		Summarize: rt.SummarizeVoiceHistory, TermGuidance: g.skins.TermGuidance,
	})
	rt.SetPublicReader(publicReader)
	store.SetCapabilityResearchValidator(skillCatalog.CheckResearchUsesWithPolicies)
	store.SetProactiveDeliveryReviewer(rt.Observer().ReviewProactiveDelivery)
	feedImages, err := publicweb.NewImageReader(cfg.Route)
	if err != nil {
		return err
	}
	rt.SetFeedImageReader(feedImages)
	var wire feed.WireService
	if rt.Editorial().FeedWireAvailable() {
		wire = feed.NewLiveWire(modelSettings.TextModels)
	}

	g.avatars, g.execAvailable, g.registry, g.rt, g.wire = avatarAssets, processes != nil, registry, rt, wire
	return nil
}

func (g *generation) bindAppCapabilities(entry agent.Entry, search settings.LiveSearch) {
	store, catalogues, client, live, log, publicReader := g.store, g.live.Catalogs, g.client, g.live, g.log, g.reader
	store.AppsStore.BindCapabilities = func(ctx context.Context) dynamicdata.Host {
		current := catalogues.Load()
		bound := harnesssecurity.WithInput(client.Pin(prompt.WithSnapshot(ctx, current.Snapshot)), []agent.Item{})
		bound = context.WithValue(bound, settings.MediaRoutesKey{}, current.Routes)
		// Reuse the background model and reviews, without the builder's tools,
		// prompts, memory or conversation.
		bg := current.Agents["app_builder"].Agent
		host := dynamic.Services{Run: entry, Background: agent.Agent{
			ID: "app_inference", Model: bg.Model, ReviewInput: bg.ReviewInput, ReviewOutput: bg.ReviewOutput,
		},
			Search: search, Read: publicReader, Images: store, Log: log,
			Generate: live.GenerateImage,
		}
		return func(_ context.Context, app, key string, req dynamicdata.Request) (json.RawMessage, error) {
			return host.Invoke(bound, app, key, req)
		}
	}
}

func (g *generation) configureApps(blueprints map[string]assistantdata.Blueprint) error {
	launcher, store, fileService := g.launcher, g.store, g.files
	previewRenderer, _ := launcher.(appsdata.PreviewRenderer)
	appPreviews := appPreview.New(store, previewRenderer)
	store.SetAppChangeHandler(appPreviews.Schedule)
	auditRenderer, _ := launcher.(appsdata.AuditRenderer)
	appAssets, err := fs.Sub(extensions.Skills, "skills/sprout-app-building")
	if err != nil {
		return err
	}
	blueprints[workdata.DelegationAppBuilder] = builder.Service{Files: fileService, Assets: appAssets, Renderer: auditRenderer}.Blueprint

	g.previews = appPreviews
	return nil
}

func (g *generation) configureNotifications() {
	cfg, log := g.cfg, g.log
	push := background.NotificationProvider(cfg.APNS, log)
	webPush, err := notification.NewWebPush(cfg.WebPush, cfg.Route)
	if err != nil {
		log.Warn("Web Push is unavailable", telemetry.FailureAt("push.web", err))
	}

	g.push, g.webPush = push, webPush
}

func (g *generation) handler(address string) http.Handler {
	store := g.store
	permissionService := approval.NewManagement(store, store, store, store)
	return server.New(store, server.Config{Version: releaseinfo.BuildVersion, Updates: g.updates, Permissions: permissionService, BrowserGrants: permissionService, DynamicPermissions: permissionService,
		ExecAvailable: g.execAvailable,
		ListenAddress: address, Skills: g.skills, Assets: g.assets, Logger: g.log,
		Identity: g.documents, AvatarAssets: g.avatars, Browser: g.browser, Connectors: g.connectors,
		Mailbox:          g.mailbox,
		WorkspaceFS:      g.files,
		Skins:            g.skins,
		Stickers:         g.stickers,
		Voices:           g.voices,
		Voice:            g.calls,
		Incoming:         g.incoming,
		Speech:           g.live,
		ASRChoice:        g.live.SpeechChoice,
		ModelSettings:    g.settings,
		ModelImageInput:  g.acceptsImages,
		ImageGeneration:  func() bool { return g.live.ImageProtocol(context.Background()) != "" },
		VideoGeneration:  func() bool { return inference.NewVideos(g.live.Catalogs.Load().Routes.Config.Videos).Available() },
		ArtifactPDF:      g.exporter,
		AppPreviews:      g.previews,
		FeedWire:         g.wire,
		FeedTopicPlan:    g.rt.Editorial().QueueFeedTopicPlan,
		Notifications:    g.push != nil,
		WebPushPublicKey: g.webPush.PublicKey(),
	})
}

type workerSet []func() error

func (w workerSet) start() <-chan error {
	results := make(chan error, len(w))
	var group sync.WaitGroup
	for _, run := range w {
		group.Go(func() { results <- run() })
	}
	go func() { group.Wait(); close(results) }()
	return results
}

func (g *generation) startWorkers(ctx context.Context) <-chan error {
	rt, store, log, catalog, live := g.rt, g.store, g.log, g.connectors, g.live
	checks := background.Periodic(store, g.files, g.settings.TextModels, log, catalog, g.settings.SetupReady, g.setup.ResumeInstalls)
	checks.Register(g.updates.Periodic())
	if g.watchers != nil {
		check := g.watchers.Check()
		check.Watch, check.Next = store.Changes.Watchers.Watch, store.NextWatcher
		checks.Register(check)
	}
	rt.LogInventory(ctx)
	memory.Register(checks, store, memory.NewFiles(g.documents), rt.ObserveCurrent)
	checks.Register(live.ThreadCleanup(store))
	workers := workerSet{func() error { return rt.Run(ctx) }}
	add := func(run func()) { workers = append(workers, func() error { run(); return nil }) }
	add(func() { store.WatchChanges(ctx) })
	add(func() { g.registry.Avatars.Run(live.Background(ctx), rt.ImageObservationContext) })
	add(func() { g.stickers.Run(live.Background(ctx), rt.ImageObservationContext) })
	add(func() { g.previews.Run(ctx, log) })
	if g.mailbox != nil {
		add(func() { g.mailbox.Run(live.Background(ctx)) })
	}
	add(func() { checks.Run(live.Background(ctx)) })
	add(func() {
		rt.RunActivityMonitor(live.Background(ctx), func(context.Context, string) (string, error) {
			return live.Catalogs.Load().Routes.RoleID("summary"), nil
		})
	})
	add(func() {
		background.RunConnectorResearchDelivery(live.Background(ctx), store, log, g.settings.TextModels)
	})
	if g.push != nil {
		add(func() {
			background.RunNotifications(ctx, store, notifications.Dispatcher{Store: store, Provider: g.push, AssistantName: g.assistantName}, log)
		})
	}
	if g.webPush != nil {
		add(func() {
			background.RunNotifications(ctx, store, notifications.Dispatcher{
				Store: sqlitepkg.WebPushOutbox{Store: store}, Provider: g.webPush,
				AssistantName: g.assistantName,
			}, log)
		})
	}
	if g.sync != nil {
		add(func() { g.sync.Run(ctx, store, catalog, log) })
	}
	return workers.start()
}

func (g *generation) startCovers(ctx context.Context) func() {
	store, log := g.store, g.log
	// Run once per start. Never send completion to workers (that stops the daemon).
	coversCtx, stopCovers := context.WithCancel(ctx)
	coversDone := make(chan struct{})
	go func() {
		defer close(coversDone)
		if err := store.BackfillVideoCovers(coversCtx); err != nil && coversCtx.Err() == nil {
			log.Warn("video cover backfill incomplete", telemetry.FailureAt("cover.backfill", err))
		}
	}()
	return func() { stopCovers(); <-coversDone }
}

func (g *generation) wait(ctx context.Context, cancel context.CancelFunc, workers <-chan error) error {
	voiceCalls := g.calls
	var cause error
	select {
	case <-ctx.Done():
	case cause = <-workers:
	}
	cancel()
	if expectedStop(cause) {
		cause = nil
	}

	shutdown, cancelShutdown := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancelShutdown()
	if err := voiceCalls.Wait(shutdown); err != nil {
		cause = errors.Join(cause, fmt.Errorf("shut down voice calls: %w", err))
	}
	for {
		select {
		case err, ok := <-workers:
			if !ok {
				return cause
			}
			if !expectedStop(err) {
				cause = errors.Join(cause, err)
			}
		case <-shutdown.Done():
			return errors.Join(cause, errors.New("daemon shutdown timed out"))
		}
	}
}
