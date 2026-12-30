package tools

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type VideoService interface {
	VideoProfile(context.Context) media.VideoProfile
	GenerateVideo(context.Context, media.VideoRequest) (media.GeneratedVideo, error)
}
type FirstFrame func(context.Context, []byte) ([]byte, error)

type avatarCapabilities struct {
	HasImages       bool   `json:"image_configured"`
	ImageReason     string `json:"image_reason,omitempty"`
	VideoReason     string `json:"video_reason,omitempty"`
	ImageReferences bool   `json:"image_references"`
	VideoInput      string `json:"video_input,omitempty"`
	profile         media.VideoProfile
}

func (a *Avatars) capabilities(ctx context.Context) avatarCapabilities {
	var c avatarCapabilities
	protocol := a.images.ImageProtocol(ctx)
	c.HasImages = protocol != ""
	switch protocol {
	case "":
		c.ImageReason = "请先在设置的「服务配置 → 模型配置 → 图像生成」选择图片生成模型。没有可选模型时，先在「模型提供商」添加账号。"
	case "bailian-token-plan-image", media.RuntimeImage:
		c.ImageReferences = true
	default:
		c.ImageReason = "当前图片模型不支持参考图。请在设置的「服务配置 → 模型配置 → 图像生成」换用支持参考图的模型。"
	}
	if a.videos != nil {
		c.profile = a.videos.VideoProfile(ctx)
	}
	c.VideoInput = c.profile.Mode
	switch {
	case c.profile.Model == "":
		c.VideoReason = "动态头像需要视频生成模型。请在设置的「服务配置 → 模型配置 → 视频生成」选择模型。没有可选模型时，先在「模型提供商」添加账号。"
	case c.VideoInput != media.VideoEnds && c.VideoInput != media.VideoFirst && c.VideoInput != media.VideoReference:
		c.VideoReason = "当前视频模型不支持用图片生成视频。请在设置的「服务配置 → 模型配置 → 视频生成」换用支持图片的模型。"
	case a.frame == nil:
		c.VideoReason = "此服务端无法解码视频首帧，暂时不能制作动态头像。"
	}
	return c
}

type motionStatus struct {
	Legacy  []string          `json:"legacy,omitempty"`
	Ready   []string          `json:"ready"`
	Pending []string          `json:"pending,omitempty"`
	Failed  map[string]string `json:"failed,omitempty"`
	Skipped []string          `json:"skipped,omitempty"`
	RetryAt int64             `json:"retry_at,omitempty"`
}

func (a *Avatars) report(ctx context.Context, state data.AvatarState) avatarStatus {
	out := a.status(state)
	out.avatarCapabilities = a.capabilities(ctx)
	out.Motion.Ready = []string{}
	for i, name := range data.VideoNames() {
		path, _ := identity.Slot(state, "status."+name, "video", "light")
		ready := path != "" && a.exists(path)
		if ready && state.Job != nil {
			file := state.Job.Assets.Light[i]
			ready = a.exists(file.Frame)
			if ready && file.Recipe != data.MotionRecipe {
				out.Motion.Legacy = append(out.Motion.Legacy, name)
			}
		}
		if ready {
			out.Motion.Ready = append(out.Motion.Ready, name)
		}
		var slot data.VideoSlot
		if state.Job != nil {
			slot = state.Job.Motion.Videos[i]
		}
		if ready && slot.Status == "ready" {
			continue
		}
		switch slot.Status {
		case "":
			if !ready {
				out.Motion.Skipped = append(out.Motion.Skipped, name)
			}
		case "failed", "ready":
			if out.Motion.Failed == nil {
				out.Motion.Failed = map[string]string{}
			}
			reason := slot.Reason
			if reason == "" {
				reason = "unavailable"
			}
			out.Motion.Failed[name] = reason
		default:
			out.Motion.Pending = append(out.Motion.Pending, name)
			out.Motion.RetryAt = state.Job.RetryAt
		}
	}
	return out
}

func (a *Avatars) plan(current data.AvatarState, c data.Candidate, origin string, caps avatarCapabilities, change *data.AvatarUpdate) *data.AvatarJob {
	same := current.Job != nil && current.Job.CandidateID == c.ID
	manualWork := false
	if same {
		*change = data.AvatarUpdate{ExpectedRevision: &current.Revision}
		// Preserve the provider budget and any pending notification.
		if (current.Job.Status == "pending" || current.Job.Status == "running") && (current.Job.Motion.Profile.Mode != "" || caps.VideoReason != "") {
			return nil
		}
		for i, path := range []*string{current.DarkmodeImagePath, current.WorkingImagePath, current.WorkingDarkmodeImagePath} {
			var active string
			if path != nil {
				active = *path
			}
			if active != c.Assets.Images[i] {
				// Preserve explicit uploads, including the manual work override.
				c.Assets.Images[i], c.Assets.ImageRecipes[i] = active, data.MotionRecipe
				manualWork = manualWork || i == data.WorkingImage
			}
		}
	}
	for i, path := range c.Assets.Images {
		if path != "" && !a.exists(path) {
			c.Assets.Images[i] = ""
		}
	}
	for i, file := range c.Assets.Light {
		if file.Video != "" && (!a.exists(file.Video) || !a.exists(file.Frame) || i == data.Working && manualWork) {
			c.Assets.Light[i] = data.MotionFile{}
			if same {
				change.MediaChanged = true
			}
		}
	}
	job := &data.AvatarJob{ID: record.NewID(), CandidateID: c.ID, Assets: c.Assets, Status: "pending"}
	if !same {
		change.DarkmodeImagePath = &job.Assets.Images[data.DarkImage]
		change.WorkingImagePath = &job.Assets.Images[data.WorkingImage]
		change.WorkingDarkmodeImagePath = &job.Assets.Images[data.WorkingDarkImage]
	}
	needed := false
	if caps.VideoReason == "" {
		job.Motion.Profile = caps.profile
		for i, file := range job.Assets.Light {
			// Switching back reuses playable files. Explicitly selecting the
			// current candidate upgrades only the states that still need it.
			if file.Video != "" {
				fallback := (i == data.Idle || i == data.Milestone) && file.Frame == current.ImagePath &&
					(caps.ImageReferences || job.Assets.Images[data.PortraitImage] != "")
				if !same || file.Recipe == data.MotionRecipe && !fallback {
					continue
				}
			}
			if slot := requiredImage(i, caps.VideoInput); slot >= 0 {
				if job.Assets.Images[slot] == "" && !caps.ImageReferences {
					continue
				}
				if caps.ImageReferences && job.Assets.Images[slot] != "" && job.Assets.ImageRecipes[slot] != data.MotionRecipe {
					job.Slots[slot].Replace = true
				}
			}
			job.Motion.Videos[i].Status = "pending"
			needed = true
		}
		if job.Motion.Videos[data.Idle].Status == "pending" {
			job.Motion.Origin, job.Motion.NoticeID = origin, job.ID
		}
	}
	// A request to fill only other slots must not revoke an already queued
	// idle message for this same selection, or queue a second message.
	if same && job.Motion.Videos[data.Idle].Status != "pending" && current.Job.Motion.Outcome == "ready" && c.Assets.Light[data.Idle].Video != "" {
		job.Motion.NoticeID = current.Job.Motion.NoticeID
		job.Motion.Origin = current.Job.Motion.Origin
		job.Motion.Outcome = "ready"
	}
	if caps.ImageReferences {
		for slot := range job.Slots {
			needed = needed || needsImage(job, slot)
		}
	}
	if !needed {
		if same && !change.MediaChanged {
			return nil
		}
		job.Status = imageStatus(job)
	}
	return job
}

func (a *Avatars) exists(path string) bool {
	f, _, err := a.assets.OpenMedia(path)
	if err != nil {
		return false
	}
	f.Close()
	return true
}
