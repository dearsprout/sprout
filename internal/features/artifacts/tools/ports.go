package tools

import (
	"context"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/work/resources"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type Tools struct {
	*assistantdata.Registration
	Artifacts       ArtifactStore
	Images          ImageGenerator
	CurrentAvatar   func(context.Context) ([]byte, error)
	imageSlots      chan struct{}
	ModelImageInput func(string) bool
	StickerImage    func(context.Context, string) (media.ModelImage, error)
	Resources       resources.ResourceStore
	Store           any
	Speech          SpeechGenerator
	Videos          VideoGenerator
	VideoFrames     *VideoFrames
	WorkspaceFiles  workspacefs.Service
}
