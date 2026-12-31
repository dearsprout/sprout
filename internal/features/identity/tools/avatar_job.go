package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Snapshot func(context.Context) (context.Context, error)

// One worker per instance. A running row survives shutdown and resumes from
// the last committed slots, using the same provider keys for unfinished work.
func (a *Avatars) Run(ctx context.Context, capture Snapshot) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if err := a.ProcessJob(ctx, capture); err != nil && ctx.Err() == nil && !errors.Is(err, record.ErrConflict) {
			slog.WarnContext(ctx, "avatar", "stage", "variants", "error_kind", "worker")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type variantResult struct {
	slot int
	rendering
}

func usesKeyboard(job data.AvatarJob) bool {
	return job.HasLimbs && job.Species != "formless"
}

func (a *Avatars) variant(ctx context.Context, job data.AvatarJob, slot int, base string) rendering {
	spec := [data.ImageCount]struct{ kind, prompt string }{
		data.DarkImage:        {"dark", "avatar/status-dark"},
		data.WorkingImage:     {"working", "avatar/status-working"},
		data.WorkingDarkImage: {"working_dark", "avatar/status-working-dark"},
		data.MakingImage:      {"making_something", "avatar/status-making"},
		data.MilestoneImage:   {"milestone_level_up", "avatar/status-milestone"},
		data.PortraitImage:    {"portrait", "avatar/status-portrait"},
		data.WakingImage:      {"waking", "avatar/status-waking"},
	}[slot]
	if slot == data.WorkingImage && !usesKeyboard(job) {
		spec.prompt = "avatar/status-working-formless"
	}
	raw, err := a.read(base)
	if err != nil {
		return rendering{err: err}
	}
	ref, err := artifacts.PrepareReference(raw)
	if err != nil {
		return rendering{err: err}
	}
	prompt := strings.TrimSpace(prompts.Resolve(ctx, spec.prompt))
	return a.render(ctx, fmt.Sprintf("%s-%d", job.ID, slot), spec.kind, "", prompt, job.Slots[slot].Correction, []media.ImageReference{ref})
}

// All mutations, including provider submission acknowledgements, are
// serialized by this loop. Workers see value snapshots and do no DB writes.
type avatarPass struct {
	ctx                  context.Context
	a                    *Avatars
	job                  data.AvatarJob
	main                 string
	workers              sync.WaitGroup
	images, videos       int
	started              [data.ImageCount]bool
	active               [data.VideoCount]bool
	throttled            bool
	waitImage, waitVideo bool
	imageResults         chan variantResult
	videoResults         chan videoResult
}

func (p *avatarPass) save(change data.AvatarUpdate) error {
	m := &p.job.Motion
	if status := m.Videos[data.Idle].Status; m.Origin != "" && (status == "ready" || status == "failed") {
		m.Outcome = status
	}
	_, err := p.a.store.AdvanceAvatarJob(p.ctx, p.job, change)
	return err
}

func (a *Avatars) ProcessJob(ctx context.Context, capture Snapshot) error {
	a.worker.Lock()
	defer a.worker.Unlock()
	ids, err := a.store.AvatarCleanup(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := a.assets.RemoveMotion(id); err != nil {
			continue
		}
		if err := a.store.FinishAvatarCleanup(ctx, id); err != nil {
			return err
		}
	}
	state, err := a.store.Avatar(ctx)
	if err != nil || state.Job == nil {
		return err
	}
	job := *state.Job
	if (job.Status != "pending" && job.Status != "running") || job.RetryAt > time.Now().Unix() {
		return nil
	}
	if capture != nil {
		ctx, err = capture(ctx)
		if err != nil {
			return err
		}
	}
	images, videos := false, false
	for slot, st := range job.Slots {
		images = images || !st.Failed && needsImage(&job, slot)
	}
	for _, st := range job.Motion.Videos {
		videos = videos || st.Status == "pending" || st.Status == "submitted"
	}
	if (images || videos) && !(images && quota.Available(ctx, "@image") || videos && quota.Available(ctx, "@video")) {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	p := &avatarPass{ctx: ctx, a: a, job: job, main: state.ImagePath, imageResults: make(chan variantResult, len(job.Slots)), videoResults: make(chan videoResult, 2*videoParallel)}
	defer func() { cancel(); p.workers.Wait() }()
	p.job.Status, p.job.RetryAt = "running", 0
	caps := a.capabilities(ctx)
	for i, v := range job.Motion.Videos {
		switch v.Status {
		case "submitting":
			p.job.Motion.Videos[i].Status, p.job.Motion.Videos[i].Reason = "failed", "unconfirmed"
		case "submitted", "pending":
			if caps.VideoReason != "" || job.Motion.Profile != caps.profile {
				p.job.Motion.Videos[i].Status, p.job.Motion.Videos[i].Reason = "failed", "unavailable"
			}
		}
	}
	for i, path := range []*string{state.DarkmodeImagePath, state.WorkingImagePath, state.WorkingDarkmodeImagePath} {
		if path != nil && a.exists(*path) {
			p.job.Assets.Images[i] = *path
		}
	}
	if err = p.save(data.AvatarUpdate{}); err != nil {
		return err
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		p.waitImage = p.waitImage || !quota.Available(ctx, "@image")
		p.waitVideo = p.waitVideo || !quota.Available(ctx, "@video")
		if !p.waitImage {
			p.launchImages(caps.ImageReferences)
		}
		if err = p.launchVideos(); err != nil {
			return err
		}
		if p.images+p.videos == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			current, err := a.store.Avatar(ctx)
			if err != nil {
				return err
			}
			if current.Job == nil || current.Job.ID != job.ID {
				return record.ErrConflict
			}
		case r := <-p.imageResults:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.images--
			if err = p.applyVariant(r); err != nil {
				return err
			}
		case r := <-p.videoResults:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if r.ack != nil {
				v := &p.job.Motion.Videos[r.index]
				v.Status, v.TaskID = "submitted", r.task
				err = p.save(data.AvatarUpdate{})
				r.ack <- err
			} else {
				err = p.finishVideo(r)
			}
			if err != nil {
				return err
			}
		}
	}
	if p.waitImage && images || p.waitVideo && videos {
		p.job.Status = "pending"
	} else {
		p.job.Status = imageStatus(&p.job)
	}
	return p.save(data.AvatarUpdate{})
}

func imageStatus(job *data.AvatarJob) string {
	img := job.Assets.Images
	switch {
	case job.RetryAt != 0:
		return "pending"
	case img[data.PortraitImage] != "" && img[data.DarkImage] != "" && img[data.WorkingImage] != "" && img[data.WorkingDarkImage] != "":
		return "ready"
	case img[data.PortraitImage] != "" || img[data.DarkImage] != "" || img[data.WorkingImage] != "" || img[data.WorkingDarkImage] != "":
		return "partial"
	default:
		return "failed"
	}
}

// A rate-limited portrait remains pending. Only a final failure releases
// the dependent dark image and videos to use the full-body image.
func (p *avatarPass) portrait() string {
	if p.job.Slots[data.PortraitImage].Failed {
		return p.main
	}
	return p.job.Assets.Images[data.PortraitImage]
}

func needsImage(job *data.AvatarJob, slot int) bool {
	img := job.Assets.Images
	videos := &job.Motion.Videos
	if job.Slots[slot].Replace {
		return true
	}
	// A dark image made from a fallback can be replaced once its new
	// light source exists, even after switching away or restarting.
	if job.Assets.ImageRecipes[slot] != data.MotionRecipe {
		if slot == data.DarkImage && img[data.PortraitImage] != "" ||
			slot == data.WorkingDarkImage && job.Assets.ImageRecipes[data.WorkingImage] == data.MotionRecipe {
			return true
		}
	}
	if img[slot] != "" {
		return false
	}
	switch slot {
	case data.PortraitImage:
		return job.Assets.Light[data.Idle].Video == "" || videos[data.Idle].Status == "pending" ||
			videos[data.Milestone].Status == "pending" || img[data.DarkImage] == ""
	case data.MakingImage:
		return videos[data.Making].Status == "pending"
	case data.MilestoneImage:
		return videos[data.Milestone].Status == "pending" && job.Motion.Profile.Mode == media.VideoEnds
	case data.WakingImage:
		return videos[data.Waking].Status == "pending"
	}
	return true
}

// Staged replacements never use a superseded image as input. The published
// video still holds its original frame until the pair is replaced.
func (p *avatarPass) inputImage(slot int) string {
	if p.job.Slots[slot].Replace {
		return ""
	}
	return p.job.Assets.Images[slot]
}

func (p *avatarPass) launchImages(available bool) {
	for _, slot := range [...]int{
		data.PortraitImage, data.WorkingImage, data.WakingImage, data.MakingImage,
		data.MilestoneImage, data.DarkImage, data.WorkingDarkImage,
	} {
		if p.images >= 4 {
			return
		}
		if p.started[slot] || p.job.Slots[slot].Failed || !needsImage(&p.job, slot) {
			continue
		}
		if !available {
			p.job.Slots[slot].Failed = true
			continue
		}
		base := p.main
		switch slot {
		case data.DarkImage:
			base = p.portrait()
		case data.WorkingDarkImage:
			base = p.inputImage(data.WorkingImage)
		}
		if base == "" {
			continue
		}
		job := p.job
		p.started[slot] = true
		p.images++
		p.workers.Go(func() { p.imageResults <- variantResult{slot, p.a.variant(p.ctx, job, slot, base)} })
	}
}

func (p *avatarPass) applyVariant(r variantResult) error {
	slot := &p.job.Slots[r.slot]
	var update data.AvatarUpdate
	switch {
	case errors.Is(r.err, quota.ErrPaused):
		p.waitImage = true
		slot.Correction = r.correction
	case errors.Is(r.err, media.ErrImageLimited) && slot.Failures < 3:
		backoff(&p.job, slot.Failures)
		slot.Failures++
		slot.Correction = r.correction
	case r.err != nil || r.inspection == "fallback" || r.slot == data.PortraitImage && !square(r.body):
		slot.Failed = true
		if r.err != nil {
			slot.Reason = imageErrorKind(r.err)
		}
	default:
		var path string
		var err error
		if r.slot >= data.MakingImage {
			path, err = p.a.assets.SaveMotion(p.job.CandidateID, r.body, false)
		} else {
			path, _, err = p.a.assets.SaveImage(bytes.NewReader(r.body))
		}
		if err != nil {
			slot.Failed = true
			break
		}
		slot.Replace = false
		p.job.Assets.Images[r.slot] = path
		p.job.Assets.ImageRecipes[r.slot] = data.MotionRecipe
		switch r.slot {
		case data.PortraitImage:
			update.MediaChanged = p.job.Assets.Light[data.Idle].Video == ""
		case data.DarkImage:
			if p.job.Assets.Images[data.PortraitImage] == "" {
				p.job.Assets.ImageRecipes[r.slot] = 0
			}
			update.DarkmodeImagePath = &path
		case data.WorkingImage:
			update.WorkingImagePath = &path
		case data.WorkingDarkImage:
			update.WorkingDarkmodeImagePath = &path
		}
		slot.Unchecked = r.inspection == "unchecked"
		slot.Correction = ""
	}
	return p.save(update)
}
