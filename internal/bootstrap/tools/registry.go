package tools

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	processcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/process"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	alarmstools "github.com/dearsprout/sprout/internal/features/alarms/tools"
	appstools "github.com/dearsprout/sprout/internal/features/apps/tools"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	"github.com/dearsprout/sprout/internal/features/browser/grounding"
	browsertools "github.com/dearsprout/sprout/internal/features/browser/tools"
	chattools "github.com/dearsprout/sprout/internal/features/chat/tools"
	connectorstools "github.com/dearsprout/sprout/internal/features/connectors/tools"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	delegationtools "github.com/dearsprout/sprout/internal/features/delegation/tools"
	feedtools "github.com/dearsprout/sprout/internal/features/feed/tools"
	goalstools "github.com/dearsprout/sprout/internal/features/goals/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	identitytools "github.com/dearsprout/sprout/internal/features/identity/tools"
	"github.com/dearsprout/sprout/internal/features/memory"
	memorytools "github.com/dearsprout/sprout/internal/features/memory/tools"
	"github.com/dearsprout/sprout/internal/features/notifications"
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	permissiontools "github.com/dearsprout/sprout/internal/features/permissions/tools"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	proactivitytools "github.com/dearsprout/sprout/internal/features/proactivity/tools"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	processtools "github.com/dearsprout/sprout/internal/features/process/tools"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	schedulestools "github.com/dearsprout/sprout/internal/features/schedules/tools"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	skillstools "github.com/dearsprout/sprout/internal/features/skills/tools"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	voicetools "github.com/dearsprout/sprout/internal/features/voice/tools"
	webtools "github.com/dearsprout/sprout/internal/features/web/tools"
	"github.com/dearsprout/sprout/internal/features/widgets"
	widgetdata "github.com/dearsprout/sprout/internal/features/widgets/contract"
	widgettools "github.com/dearsprout/sprout/internal/features/widgets/tools"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/features/work/resources"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Store is the composition input only; handlers consume the domain ports below.
type Store interface {
	delegationdata.ConversationStore
	schedulestools.TaskStore
	proactivitytools.PreferenceStore
	resources.ResourceStore
	goalstools.GoalStore
	artifactstools.ArtifactStore
}

func WithWatchers(s *watchers.Service) Option { return func(r *Registry) { r.scripts = s } }

type Registry struct {
	scripts  *watchers.Service
	caller   voicetools.Caller
	push     notifications.Provider
	setup    *setuptools.Service
	instance setuptools.Instance
	*dispatch.Dispatcher

	browserGrounding grounding.Model
	processControls  processtools.ProcessControls
	workspaceFiles   workspacefs.Service
	modelImageInput  func(string) bool
	stickerImage     func(context.Context, string) (media.ModelImage, error)
	store            any // Optional domain capabilities are asserted at their registration sites.
	conversation     delegationdata.ConversationStore
	tasks            schedulestools.TaskStore
	preferences      proactivitytools.PreferenceStore
	resources        resources.ResourceStore
	goals            goalstools.GoalStore
	artifacts        artifactstools.ArtifactStore

	skills        *skills.Catalog
	search        webcap.Searcher
	subagentModel func(context.Context, string) (string, error)
	images        artifactstools.ImageGenerator
	avatarAssets  identity.MediaService
	avatarFrame   identitytools.FirstFrame
	avatarModel   identitytools.AvatarModel
	Avatars       *identitytools.Avatars
	speech        artifactstools.SpeechGenerator
	videos        artifactstools.VideoGenerator
	videoFrames   *artifactstools.VideoFrames
	publicReader  func(context.Context, string) (publicwebcontract.Page, error)
}

func (r *Registry) Paths() workspacefs.Paths {
	if r.workspaceFiles == nil {
		return workspacefs.Paths{}
	}
	return r.workspaceFiles.Paths()
}

func New(store Store, catalogue *skills.Catalog, search webcap.Searcher, documents *identity.Documents, manager browserdata.Browser, connectors connectorstools.Connectors, opts ...Option) *Registry {
	if catalogue == nil {
		catalogue = &skills.Catalog{}
	}
	r := &Registry{videoFrames: &artifactstools.VideoFrames{Decode: video.Frames}, store: store, conversation: store, tasks: store, preferences: store, resources: store, goals: store, artifacts: store, skills: catalogue, search: search, Dispatcher: dispatch.New()}
	if video.Available {
		r.avatarFrame = func(ctx context.Context, body []byte) ([]byte, error) { return video.ThumbnailAt(ctx, body, 0) }
	}
	for _, opt := range opts {
		opt(r)
	}
	r.HasImages = func(ctx context.Context) bool { return r.images != nil && r.images.ImageProtocol(ctx) != "" }
	r.HasVideos = func(ctx context.Context) bool { return r.videos != nil && r.videos.VideoAvailable(ctx) }
	r.schedulesTools().RegisterTasks()
	r.proactivityTools().RegisterPreferences()
	r.proactivityTools().RegisterWatchers()
	if documents != nil {
		memorytools.Register(r.Registration, memory.NewFiles(documents), r.conversation)
	} else {
		memorytools.Register(r.Registration, nil, r.conversation)
	}
	r.goalsTools().RegisterGoals()
	r.artifactsTools().RegisterFiles()
	r.artifactsTools().RegisterModelFiles()
	r.processTools().RegisterProcessControls()
	art := r.artifactsTools()
	if r.avatarAssets != nil {
		avatars := r.identityTools()
		videos, _ := r.videos.(identitytools.VideoService)
		r.Avatars = avatars.RegisterAvatar(r.avatarAssets, documents, art, r.avatarModel, videos, r.avatarFrame)
		if r.Avatars != nil {
			art.CurrentAvatar = r.Avatars.Current
		}
	}
	art.RegisterImageGeneration()
	art.RegisterPresent()
	art.RegisterSpeech()
	art.RegisterVideoGeneration()
	r.chatTools().RegisterQuickReplies()
	if reactor, ok := r.store.(chattools.Reactor); ok {
		r.chatTools().RegisterReaction(reactor)
	}
	if store, ok := r.store.(widgets.Store); ok {
		widgettools.Register(r.Registration, widgets.Service{Store: store}, r.workspaceFiles)
	}
	r.browserTools().RegisterBrowserReport()
	r.feedTools().RegisterFeed()
	r.appsTools().RegisterApps()
	r.appsTools().RegisterDynamicAppPlanning()
	r.alarmsTools().RegisterIOSAlarms()
	voicetools.Register(r.Registration, r.caller)
	r.delegationTools().RegisterAgents()
	r.skillsTools().RegisterSkills()
	r.connectorsTools().RegisterConnectors(connectors)
	r.connectorsTools().RegisterConnectorCalls(connectors)
	if documents != nil {
		r.identityTools().RegisterIdentity(documents)
	}
	if manager != nil {
		r.browserTools().RegisterBrowser(manager)
	}
	r.webTools().RegisterSearch()
	r.delegationTools().RegisterSpecializedTasks(manager)
	ps, _ := r.store.(permissiontools.Store)
	permissiontools.Register(r.Registration, ps, connectors)
	if r.instance != nil {
		setuptools.RegisterInstance(r.Registration, r.instance)
	}
	if r.setup != nil {
		r.setup.Register(r.Registration)
	}
	r.RegisterNamespaces()
	return r
}
func (r *Registry) OnboardingCapabilities(ctx context.Context) onboardingdata.Capabilities {
	if r.setup == nil {
		return onboardingdata.Capabilities{Connectors: []string{}, Missing: []string{}}
	}
	return r.setup.OnboardingCapabilities(ctx)
}

func (r *Registry) browserTools() *browsertools.Tools {
	return &browsertools.Tools{Registration: r.Registration, BrowserGrounding: r.browserGrounding, ModelImageInput: r.modelImageInput, Conversation: r.conversation, WorkspaceFiles: r.workspaceFiles}
}
func (r *Registry) webTools() *webtools.Tools {
	return &webtools.Tools{Registration: r.Registration, PublicReader: r.publicReader, Search: r.search, Store: r.store}
}
func (r *Registry) delegationTools() *delegationtools.Tools {
	return &delegationtools.Tools{Registration: r.Registration, Conversation: r.conversation, PublicReader: r.publicReader, Search: r.search, Store: r.store, SubagentModel: r.subagentModel}
}
func (r *Registry) connectorsTools() *connectorstools.Tools {
	return &connectorstools.Tools{Registration: r.Registration, Store: r.store}
}
func (r *Registry) artifactsTools() *artifactstools.Tools {
	return &artifactstools.Tools{Registration: r.Registration, Artifacts: r.artifacts, Images: r.images, ModelImageInput: r.modelImageInput, StickerImage: r.stickerImage, Resources: r.resources, Store: r.store, Speech: r.speech, Videos: r.videos, VideoFrames: r.videoFrames, WorkspaceFiles: r.workspaceFiles}
}
func (r *Registry) appsTools() *appstools.Tools {
	t := &appstools.Tools{Registration: r.Registration, Store: r.store}
	if _, ok := r.store.(interface {
		DraftFrame(context.Context, string, string, int) (media.ModelImage, error)
	}); ok && r.artifacts != nil && r.workspaceFiles != nil {
		t.Preview = r.artifactsTools().DraftPreview
	}
	return t
}
func (r *Registry) schedulesTools() *schedulestools.Tools {
	return &schedulestools.Tools{Registration: r.Registration, PublicReader: r.publicReader, Store: r.store, Tasks: r.tasks}
}
func (r *Registry) identityTools() *identitytools.Tools {
	return &identitytools.Tools{Registration: r.Registration, Store: r.store, Workspace: r.workspaceFiles}
}
func (r *Registry) goalsTools() *goalstools.Tools {
	return &goalstools.Tools{Registration: r.Registration, Goals: r.goals, Store: r.store}
}
func (r *Registry) alarmsTools() *alarmstools.Tools {
	return &alarmstools.Tools{Registration: r.Registration, Store: r.store, Push: r.push}
}
func (r *Registry) chatTools() *chattools.Tools {
	return &chattools.Tools{Registration: r.Registration}
}
func (r *Registry) proactivityTools() *proactivitytools.Tools {
	watchers, _ := r.store.(proactivitydata.WatcherStore)
	return &proactivitytools.Tools{Registration: r.Registration, Preferences: r.preferences, Watchers: watchers, Scripts: r.scripts}
}
func (r *Registry) processTools() *processtools.Tools {
	return &processtools.Tools{Registration: r.Registration, ProcessControls: r.processControls, Store: r.store}
}
func (r *Registry) feedTools() *feedtools.Tools {
	return &feedtools.Tools{Registration: r.Registration, Store: r.store}
}
func (r *Registry) skillsTools() *skillstools.Tools {
	return &skillstools.Tools{Registration: r.Registration, Skills: r.skills}
}

func (r *Registry) RecoverInterruptedDelegation(ctx context.Context, w workdata.Work, call rttool.Call) (string, bool, error) {
	return r.delegationTools().RecoverInterruptedDelegation(ctx, w, call)
}
func (r *Registry) ResolveModelImages(ctx context.Context, w workdata.Work, items []agent.Item) ([]agent.Item, error) {
	return r.artifactsTools().ResolveModelImages(ctx, w, items)
}
func (r *Registry) RecoverInterruptedEffect(ctx context.Context, w workdata.Work, call rttool.Call) (string, bool, error) {
	if call.Name == voicetools.Name {
		return voicetools.Recover(ctx, r.store, assistantdata.Invocation{Work: w, Call: call})
	}
	if call.Name == "sprout.apply_update" && r.instance != nil {
		return r.instance.RecoverUpdate(ctx, assistantdata.Invocation{Work: w, Call: call})
	}
	if call.Name == "sprout.restart" && r.instance != nil {
		return r.instance.RecoverRestart(ctx, assistantdata.Invocation{Work: w, Call: call})
	}
	if r.Avatars != nil && (call.Name == "avatar.create" || call.Name == "avatar.edit") {
		return r.Avatars.Recover(ctx, assistantdata.Invocation{Work: w, Call: call})
	}
	switch call.Name {
	case "app.preview", artifactsdata.GenerateArtifactVideo, artifactsdata.GenerateArtifactImage, artifactsdata.GenerateSpeech, artifactsdata.Present:
		return r.artifactsTools().RecoverArtifact(ctx, assistantdata.Invocation{Work: w, Call: call})
	}
	if call.Name == "process.exec" || processcontract.IsControl(call.Name) {
		return r.processTools().RecoverProcessReply(ctx, w, call)
	}
	if call.Name == "file.write" || call.Name == "file.edit" || call.Name == "tool.exec" || call.Name == "file.apply_patch" {
		return r.artifactsTools().RecoverModelFile(w, call)
	}
	switch call.Name {
	case widgetdata.CreateHTML, widgetdata.CreateHTMLFile, widgetdata.ReviseHTML, widgetdata.Present:
		if store, ok := r.store.(widgets.Store); ok && w.InteractiveChat() {
			return widgettools.Recover(ctx, store, assistantdata.Invocation{Work: w, Call: call})
		}
	}
	return r.appsTools().RecoverInterruptedEffect(ctx, w, call)
}
