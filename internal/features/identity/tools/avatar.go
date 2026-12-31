package tools

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type avatarStore interface {
	AvatarCleanup(context.Context) ([]string, error)
	FinishAvatarCleanup(context.Context, string) error
	Avatar(context.Context) (data.AvatarState, error)
	AvatarCandidate(context.Context, string) (data.Candidate, error)
	PreviousAvatarOptions(context.Context, string) ([]data.Candidate, error)
	RecentAvatarCandidates(context.Context) ([]data.Candidate, error)
	AvatarReceipt(context.Context, workdata.Work, string, string) (string, error)
	SaveAvatarCandidates(context.Context, workdata.Work, string, string, string, string, []data.Candidate) error
	SelectAvatar(context.Context, workdata.Work, string, data.AvatarUpdate, *data.AvatarJob) (data.AvatarState, error)
	AdvanceAvatarJob(context.Context, data.AvatarJob, data.AvatarUpdate) (data.AvatarState, error)
}

type ImageService interface {
	ImageProtocol(context.Context) string
	GenerateImage(context.Context, media.ImageRequest) ([]byte, error)
	ReferenceImage(context.Context, string, string) (media.ImageReference, error)
}

// AvatarModel runs a private observation. Only inspection can fall back to
// another visual model when the main role is text-only.
type AvatarModel func(ctx context.Context, inspection bool, task observation.Task) (string, error)

type Avatars struct {
	worker                     sync.Mutex
	workspace                  files.Service
	descriptionMu              sync.Mutex
	describedPath, description string
	videos                     VideoService
	frame                      FirstFrame
	store                      avatarStore
	assets                     identity.MediaService
	documents                  *identity.Documents
	images                     ImageService
	observe                    AvatarModel
}

type recentCandidate struct {
	data.CandidateInfo
	Created time.Time `json:"created_at"`
	Active  bool      `json:"in_use"`
}

type avatarStatus struct {
	avatarCapabilities
	Motion      motionStatus `json:"motion"`
	Share       string       `json:"share,omitempty"`
	CurrentID   string       `json:"candidate_id,omitempty"`
	Default     bool         `json:"is_default"`
	Image       bool         `json:"has_image"`
	Portrait    bool         `json:"has_portrait"`
	Waking      bool         `json:"has_waking_image"`
	Dark        bool         `json:"has_darkmode_image"`
	Working     bool         `json:"has_working_image"`
	WorkingDark bool         `json:"has_working_darkmode_image"`
	Revision    int64        `json:"revision"`
	Status      string       `json:"status"`
}

func (r *Tools) RegisterAvatar(assets identity.MediaService, documents *identity.Documents, images ImageService, observe AvatarModel, videos VideoService, frame FirstFrame) *Avatars {
	store, ok := r.Store.(avatarStore)
	if !ok || assets == nil {
		return nil
	}
	a := &Avatars{workspace: r.Workspace, store: store, assets: assets, documents: documents, images: images, observe: observe, videos: videos, frame: frame}
	request := rttool.Field{Name: "user_request", Kind: "string", Required: true, Schema: map[string]any{"type": "string", "minLength": 1, "maxLength": 4000}}
	for _, entry := range []assistantdata.Entry{
		assistantdata.MakeEntry("avatar.create", "tools/avatar-create", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, 10*time.Minute, tooldata.Show(tooldata.Plain, "正在设计形象", tooldata.Generic, "creating_image")).Needs(tooldata.Avatar), []rttool.Field{
			request,
			{Name: "num_options", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1, "maximum": 4, "default": 4}},
			{Name: "reference_images", Kind: "string_array", Schema: map[string]any{"type": "array", "items": map[string]any{"type": "string", "minLength": 1}, "minItems": 1, "maxItems": 2}},
		}, a.design),
		assistantdata.MakeEntry("avatar.edit", "tools/avatar-edit", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, 10*time.Minute, tooldata.Show(tooldata.Plain, "正在生成形象", tooldata.Generic, "creating_image")).Needs(tooldata.Avatar), []rttool.Field{request, rttool.Optional("candidate_id"), rttool.Optional("look_image")}, a.design),
		assistantdata.MakeEntry("avatar.get", "tools/avatar-get", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看形象", tooldata.Generic, tooldata.NoActivity)), nil, a.get),
		assistantdata.MakeEntry("avatar.set", "tools/avatar-set", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "更换形象", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("candidate_id")}, a.set),
		assistantdata.MakeEntry("avatar.clear", "tools/avatar-clear", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "恢复默认形象", tooldata.Generic, tooldata.NoActivity)), nil, a.set),
	} {
		entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
		r.Entries.Set(entry.Spec.Name, entry)
	}
	return a
}

func (a *Avatars) Current(ctx context.Context) ([]byte, error) {
	state, err := a.store.Avatar(ctx)
	if err != nil {
		return nil, err
	}
	return a.read(identity.ResolveAvatar(state).ImagePath)
}

func (a *Avatars) read(path string) ([]byte, error) {
	file, _, err := a.assets.OpenImage(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, identity.MaxImageSize+1))
}

func (a *Avatars) status(state data.AvatarState) avatarStatus {
	exists := func(path *string) bool {
		if path == nil || *path == "" {
			return false
		}
		f, _, err := a.assets.OpenImage(*path)
		if err != nil {
			return false
		}
		f.Close()
		return true
	}
	resolved := identity.ResolveAvatar(state)
	v := avatarStatus{Default: state.ImagePath == "", Revision: state.Revision, Image: exists(&resolved.ImagePath), Dark: exists(resolved.DarkmodeImagePath), Working: exists(resolved.WorkingImagePath), WorkingDark: exists(resolved.WorkingDarkmodeImagePath), Status: "partial"}
	if state.Job != nil {
		v.Portrait = exists(&state.Job.Assets.Images[data.PortraitImage])
		v.Waking = exists(&state.Job.Assets.Images[data.WakingImage])
		v.Status = state.Job.Status
		v.CurrentID = state.Job.CandidateID
	}
	if v.Image && v.Dark && v.Working && v.WorkingDark && (state.Job == nil || v.Portrait) {
		v.Status = "ready"
	} else if v.Status == "ready" {
		v.Status = "partial"
	}
	return v
}

func (a *Avatars) get(ctx context.Context, _ assistantdata.Invocation, _ rttool.Arguments) (any, error) {
	state, err := a.store.Avatar(ctx)
	if err != nil {
		return nil, err
	}
	items, err := a.store.RecentAvatarCandidates(ctx)
	if err != nil {
		return nil, err
	}
	result := struct {
		avatarStatus
		currentAppearance
		Candidates []recentCandidate `json:"candidates"`
	}{a.report(ctx, state), a.appearance(ctx, state, items), make([]recentCandidate, 0, len(items))}
	for _, c := range items {
		result.Candidates = append(result.Candidates, recentCandidate{c.CandidateInfo, c.CreatedAt, state.Job != nil && state.Job.CandidateID == c.ID})
	}
	return result, nil
}

const missingCandidate = rttool.InputError("找不到这张候选图，可能已删除，请重新选择")

func (a *Avatars) set(ctx context.Context, w assistantdata.Invocation, args rttool.Arguments) (any, error) {
	current, err := a.store.Avatar(ctx)
	if err != nil {
		return nil, err
	}
	empty := ""
	change := data.AvatarUpdate{ExpectedRevision: &current.Revision, ActiveStem: &empty, ImagePath: &empty, DarkmodeImagePath: &empty, WorkingImagePath: &empty, WorkingDarkmodeImagePath: &empty}
	var job *data.AvatarJob
	id := args.Text("candidate_id")
	if id != "" {
		c, err := a.store.AvatarCandidate(ctx, id)
		if errors.Is(err, record.ErrNotFound) {
			return nil, missingCandidate
		}
		if err != nil {
			return nil, err
		}
		img, err := identity.PrepareImage(c.Data)
		if err != nil {
			return nil, missingCandidate
		}
		path, stem, err := a.assets.SavePreparedImage(img)
		if err != nil {
			return nil, rttool.InputError("头像保存失败，请稍后重试")
		}
		change.ImagePath, change.ActiveStem, change.ChatThemeColor = &path, &stem, &img.ThemeColor
		job = a.plan(current, c, w.ID, a.capabilities(ctx), &change)
	}
	next, err := a.store.SelectAvatar(ctx, w.Work, id, change, job)
	if errors.Is(err, record.ErrNotFound) {
		return nil, missingCandidate
	}
	if errors.Is(err, record.ErrConflict) {
		return nil, rttool.InputError("形象已变化，请重新查看后再设置")
	}
	if err != nil {
		return nil, err
	}
	out := a.report(ctx, next)
	if id != "" {
		switch {
		case job != nil && job.Motion.Origin != "" && job.Motion.Outcome == "":
			out.Share = "after_idle"
		case current.Job == nil || current.Job.CandidateID != id:
			out.Share = "now"
		default:
			out.Share = "unchanged"
		}
	}
	return out, nil
}
