package modelsettings

import (
	"context"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

type SettingsService interface {
	LocalSpeech() data.LocalSpeech
	ChangeLocalSpeech(context.Context, int64, data.LocalChange) (data.LocalSpeech, error)
	Onboard(context.Context, int64, string) (Snapshot, error)
	RuntimeSnapshot(context.Context, bool) (Snapshot, error)
	RuntimeModel(context.Context, string, string) (RuntimeModel, error)
	Assign(context.Context, int64, data.Role, data.Selection) (Snapshot, error)
	Snapshot(context.Context, bool) (Snapshot, error)
	Set(context.Context, data.Role, string, string, int64) (Snapshot, error)
	TextModels() []string
	Create(context.Context, int64, data.NewAccount) (SavedAccount, error)
	ReplaceKey(context.Context, int64, string, string) (SavedAccount, error)
	Delete(context.Context, int64, string) (Snapshot, error)
	Usage(context.Context, int) (Usage, error)
	Quota(context.Context, string, bool) (data.Quota, error)
	CallChoice(context.Context) (string, string, error)
}
