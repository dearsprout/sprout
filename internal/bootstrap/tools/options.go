package tools

import (
	"context"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	"github.com/dearsprout/sprout/internal/features/browser/grounding"
	"github.com/dearsprout/sprout/internal/features/identity"
	identitytools "github.com/dearsprout/sprout/internal/features/identity/tools"
	mailboxtools "github.com/dearsprout/sprout/internal/features/mailbox/tools"
	"github.com/dearsprout/sprout/internal/features/notifications"
	processtools "github.com/dearsprout/sprout/internal/features/process/tools"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	"github.com/dearsprout/sprout/internal/features/skins"
	skintools "github.com/dearsprout/sprout/internal/features/skins/tools"
	"github.com/dearsprout/sprout/internal/features/stickers"
	stickertools "github.com/dearsprout/sprout/internal/features/stickers/tools"
	voicetools "github.com/dearsprout/sprout/internal/features/voice/tools"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Option func(*Registry)

func WithDeviceActions(caller voicetools.Caller, push notifications.Provider) Option {
	return func(r *Registry) { r.caller = caller; r.push = push }
}

func WithSetup(s *setuptools.Service) Option    { return func(r *Registry) { r.setup = s } }
func WithInstance(i setuptools.Instance) Option { return func(r *Registry) { r.instance = i } }

func WithBrowserGrounding(model grounding.Model) Option {
	return func(r *Registry) { r.browserGrounding = model }
}

func WithAvatarAssets(assets identity.MediaService) Option {
	return func(r *Registry) { r.avatarAssets = assets }
}

func WithAvatarFrame(frame identitytools.FirstFrame) Option {
	return func(r *Registry) { r.avatarFrame = frame }
}

func WithAvatarModel(model identitytools.AvatarModel) Option {
	return func(r *Registry) { r.avatarModel = model }
}

func WithImageGenerator(images artifactstools.ImageGenerator) Option {
	return func(r *Registry) { r.images = images }
}

func WithSpeechGenerator(speech artifactstools.SpeechGenerator) Option {
	return func(r *Registry) { r.speech = speech }
}

func WithVideoGenerator(videos artifactstools.VideoGenerator) Option {
	return func(r *Registry) { r.videos = videos }
}

func WithPublicReader(reader func(context.Context, string) (publicwebcontract.Page, error)) Option {
	return func(r *Registry) { r.publicReader = reader }
}

func WithSubagentModel(selectModel func(context.Context, string) (string, error)) Option {
	return func(r *Registry) { r.subagentModel = selectModel }
}

func WithProcessControls(service processtools.ProcessControls) Option {
	return func(r *Registry) { r.processControls = service }
}

func WithServiceLogs(reader processtools.LogReader) Option {
	return func(r *Registry) { r.processTools().RegisterLogs(reader) }
}

// WithWorkspaceFiles binds model file access to the same assistant home
// as the file API. It does not give a model the daemon's host filesystem.
func WithWorkspaceFiles(files workspacefs.Service) Option {
	return func(r *Registry) { r.workspaceFiles = files }
}

func WithModelImageInput(supports func(string) bool) Option {
	return func(r *Registry) { r.modelImageInput = supports }
}

func WithMailbox(reader mailboxtools.Reader, safe mailboxtools.TextCheck) Option {
	return func(r *Registry) { mailboxtools.Register(r.Registration, reader, safe) }
}

func WithSkins(s *skins.Service) Option {
	return func(r *Registry) { skintools.Register(r.Registration, s) }
}

func WithStickers(s *stickers.Service) Option {
	return func(r *Registry) {
		r.stickerImage = s.ModelImage
		stickertools.Register(r.Registration, s, r.artifactsTools().ReadSessionImage)
	}
}
