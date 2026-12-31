package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"image"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

const (
	// Every supported model accepts this length. It matches the bundled avatar;
	// shorter loops repeat a blink or a breath too often.
	videoSeconds  = 5
	videoParallel = 2
	videoBudget   = 5
)

// Idle and milestone can use the main image if no portrait is available.
// Other required artwork must pass inspection before we submit a video.
func requiredImage(i int, mode string) int {
	switch i {
	case data.Waking:
		return data.WakingImage
	case data.Working:
		return data.WorkingImage
	case data.Making:
		return data.MakingImage
	case data.Milestone:
		if mode == media.VideoEnds {
			return data.MilestoneImage
		}
	}
	return -1
}

func motionPrompt(ctx context.Context, job data.AvatarJob, i int) string {
	input := "avatar/motion-reference"
	switch job.Motion.Profile.Mode {
	case media.VideoEnds:
		input = "avatar/motion-ends"
	case media.VideoFirst:
		input = "avatar/motion-first"
	}
	action := "avatar/motion-human"
	switch {
	case !usesKeyboard(job):
		action = "avatar/motion-formless"
	case job.Species == "natural_animal" || job.Species == "mythical":
		action = "avatar/motion-animal"
	}
	state := [...]string{"avatar/motion-idle", "avatar/motion-waking", "avatar/motion-working", "avatar/motion-making", "avatar/motion-milestone"}[i]
	if i == data.Working && !usesKeyboard(job) {
		state = "avatar/motion-working-formless"
	}
	return strings.Join([]string{
		prompts.Resolve(ctx, "avatar/motion"),
		prompts.Resolve(ctx, input),
		prompts.Resolve(ctx, action),
		prompts.Resolve(ctx, state),
	}, "\n")
}

type videoResult struct {
	index int
	task  string
	ack   chan error
	file  data.MotionFile
	err   error
}

func square(body []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	return err == nil && cfg.Width > 0 && cfg.Height == cfg.Width
}

func (a *Avatars) videoReference(path string) (media.ImageReference, error) {
	raw, err := a.read(path)
	if err != nil || !square(raw) {
		return media.ImageReference{}, media.ErrVideoFailed
	}
	return artifacts.PrepareReference(raw)
}

func (a *Avatars) clip(ctx context.Context, job data.AvatarJob, i int, events chan<- videoResult) (data.MotionFile, error) {
	var file data.MotionFile
	slot := job.Motion.Videos[i]
	in := media.VideoRequest{Key: fmt.Sprintf("%s-%s-%d", job.ID, data.VideoNames()[i], slot.Attempts), TaskID: slot.TaskID}
	ref, err := a.videoReference(slot.Frame)
	if err != nil {
		return file, media.ErrVideoFailed
	}
	if in.TaskID == "" {
		in.Prompt = motionPrompt(ctx, job, i)
		in.Duration = videoSeconds
		in.Ratio = "1:1"
		in.References = []media.ImageReference{ref}
		switch job.Motion.Profile.Mode {
		case media.VideoEnds:
			last := ref
			if i == data.Milestone {
				last, err = a.videoReference(job.Assets.Images[data.MilestoneImage])
				if err != nil {
					return file, media.ErrVideoFailed
				}
			}
			in.References = append(in.References, last)
		case media.VideoFirst:
			in.Ratio = "" // The adapter follows the square first frame.
		case media.VideoReference:
		default:
			return file, media.ErrVideoUnavailable
		}
		in.Submitted = func(ctx context.Context, id string) error {
			ack := make(chan error, 1)
			select {
			case events <- videoResult{index: i, task: id, ack: ack}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-ack:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	limited, cancel := context.WithTimeout(ctx, media.VideoTimeout)
	defer cancel()
	out, err := a.videos.GenerateVideo(limited, in)
	if err != nil {
		return file, err
	}
	if len(out.Content) > media.MaxVideoBytes || media.ValidateVideo(out.Content) != nil {
		return file, media.ErrVideoInvalid
	}
	first, err := a.frame(ctx, out.Content)
	if err != nil || !square(first) {
		return file, media.ErrVideoInvalid
	}
	if _, _, err = image.Decode(bytes.NewReader(first)); err != nil {
		return file, media.ErrVideoInvalid
	}
	if err = ctx.Err(); err != nil {
		return file, err
	}
	path, err := a.assets.SaveMotion(job.CandidateID, out.Content, true)
	return data.MotionFile{Video: path, Frame: slot.Frame, Recipe: slot.Recipe}, err
}

func videoReason(err error) string {
	switch {
	case errors.Is(err, media.ErrVideoLimited):
		return "rate_limit"
	case errors.Is(err, media.ErrVideoRejected):
		return "rejected"
	case errors.Is(err, media.ErrVideoQuota):
		return "quota"
	case errors.Is(err, media.ErrVideoTimeout), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, media.ErrVideoUnavailable):
		return "unavailable"
	case errors.Is(err, media.ErrVideoInvalid):
		return "invalid_clip"
	}
	return "generation"
}

func attempts(job *data.AvatarJob) int {
	n := 0
	for _, v := range job.Motion.Videos {
		n += v.Attempts
	}
	return n
}

func (p *avatarPass) finishVideo(r videoResult) error {
	m := &p.job.Motion
	slot := &m.Videos[r.index]
	p.active[r.index] = false
	p.videos--
	switch {
	case r.err == nil:
		p.job.Assets.Light[r.index] = r.file
		slot.Status, slot.Reason = "ready", ""
	case errors.Is(r.err, quota.ErrPaused):
		p.waitVideo = true
		if slot.TaskID == "" {
			slot.Attempts--
			slot.Status = "pending"
		}
	case errors.Is(r.err, media.ErrVideoLimited):
		// A refused POST did not create a task. A throttled GET must
		// retain both the task number and the already charged attempt.
		if slot.TaskID == "" {
			slot.Attempts--
			slot.Status = "pending"
		}
		if slot.Limits < 3 {
			p.throttled = true
			backoff(&p.job, slot.Limits)
			slot.Limits++
		} else {
			slot.Status, slot.Reason = "failed", "rate_limit"
		}
	case errors.Is(r.err, media.ErrVideoInvalid) && slot.Attempts < 2 && attempts(&p.job) < videoBudget:
		slot.TaskID, slot.Status = "", "pending"
	default:
		slot.Status, slot.Reason = "failed", videoReason(r.err)

	}
	return p.save(data.AvatarUpdate{MediaChanged: r.err == nil})
}

// An empty result means this video must wait for its artwork or has failed.
// Milestone needs a different last frame only on models that accept it.
func (p *avatarPass) startFrame(i int) string {
	m := &p.job.Motion
	slot := requiredImage(i, m.Profile.Mode)
	if slot < 0 {
		return p.portrait()
	}
	path := p.inputImage(slot)
	if path == "" {
		if image := p.job.Slots[slot]; image.Failed {
			reason := image.Reason
			if reason == "" || reason == "generation" {
				reason = "frame"
			}
			m.Videos[i].Status, m.Videos[i].Reason = "failed", reason
		}
		return ""
	}
	if i == data.Milestone {
		return p.portrait()
	}
	return path
}

// Reserve before POST. An interrupted submission with no acknowledged ID
// is ambiguous, so recovery never issues a second billable request for it.
func (p *avatarPass) launchVideos() error {
	m := &p.job.Motion
	for i, v := range m.Videos {
		if p.active[i] || (v.Status != "pending" && v.Status != "submitted") {
			continue
		}
		if p.videos >= videoParallel {
			break
		}
		idle := m.Videos[data.Idle]
		if i != data.Idle && (idle.Status == "submitting" || idle.Status == "pending" || idle.Status == "submitted" && idle.Limits > 0) {
			break
		}
		if p.throttled || p.waitVideo {
			break
		}
		if v.TaskID == "" {
			frame := p.startFrame(i)
			if frame == "" {
				continue
			}
			m.Videos[i].Frame, m.Videos[i].Recipe = frame, data.MotionRecipe
			if attempts(&p.job) >= videoBudget {
				m.Videos[i].Status, m.Videos[i].Reason = "failed", "budget"
				continue
			}
			m.Videos[i].Attempts++
			m.Videos[i].Status = "submitting"
		}
		if err := p.save(data.AvatarUpdate{}); err != nil {
			return err
		}
		p.active[i] = true
		p.videos++
		job := p.job
		p.workers.Go(func() {
			file, err := p.a.clip(p.ctx, job, i, p.videoResults)
			p.videoResults <- videoResult{index: i, file: file, err: err}
		})
	}
	return nil
}

func backoff(job *data.AvatarJob, n int) {
	delay := [...]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}[n]
	job.RetryAt = max(job.RetryAt, time.Now().Add(delay).Unix())
}
