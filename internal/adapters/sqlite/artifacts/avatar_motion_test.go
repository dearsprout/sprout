package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type motionProvider struct {
	mode string
	run  func(context.Context, media.VideoRequest) (media.GeneratedVideo, error)
}

func (v motionProvider) VideoProfile(context.Context) media.VideoProfile {
	return media.VideoProfile{Mode: v.mode, Model: "fixture"}
}
func (v motionProvider) VideoAvailable(context.Context) bool { return true }
func (v motionProvider) GenerateVideo(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
	return v.run(ctx, in)
}

func (f *avatarFixture) motion(images artifactstools.ImageGenerator, v artifactstools.VideoGenerator, opts ...tools.Option) {
	options := []tools.Option{tools.WithAvatarAssets(identity.NewAssets(f.home)), tools.WithAvatarModel(avatarObserver), tools.WithImageGenerator(images), tools.WithVideoGenerator(v)}
	if !video.Available {
		options = append(options, tools.WithAvatarFrame(func(context.Context, []byte) ([]byte, error) { return avatarRaster(f.t, 1), nil }))
	}
	f.reg = tools.New(f.store, nil, nil, identity.NewDocuments(f.home), nil, nil, append(options, opts...)...)
}
func (f *avatarFixture) candidate(key string) string {
	f.configure(avatarObserver, func(context.Context, media.ImageRequest) ([]byte, error) { return avatarRaster(f.t, 1), nil })
	return f.read(key, "avatar.create", `{"user_request":"猫","num_options":1}`).Candidates[0].ID
}
func (f *avatarFixture) selectMotion(id string) string {
	return f.invoke("use"+id, "avatar.set", fmt.Sprintf(`{"candidate_id":%q}`, id))
}
func (f *avatarFixture) runMotion() {
	f.t.Helper()
	sqltest.Require(f.t, f.reg.Avatars.ProcessJob(f.ctx, nil))
}
func (f *avatarFixture) finishSelection(card bool) {
	f.t.Helper()
	sqltest.Require(f.t, f.store.Finish(f.ctx, f.w, "已经换好。", ""))
	m, err := f.store.Messages(f.ctx, f.w.SessionID, 2)
	sqltest.Require(f.t, err)
	if len(m) != 2 || (len(m[0].Cards) > 0) != card || m[1].Text != "已经换好。" {
		f.t.Fatal(m)
	}
}
func (f *avatarFixture) publicationCount() int {
	f.t.Helper()
	var n int
	sqltest.Require(f.t, f.store.Pool.QueryRow(`SELECT count(*) FROM work_items WHERE metadata_json->>'avatarOutcome' IS NOT NULL`).Scan(&n))
	return n
}
func (f *avatarFixture) clip() media.GeneratedVideo {
	body, err := os.ReadFile("../../../shared/media/testdata/clip.mp4")
	sqltest.Require(f.t, err)
	return media.GeneratedVideo{Content: body}
}
func (f *avatarFixture) openTurn() {
	f.t.Helper()
	_, err := f.store.Submit(f.ctx, workdata.Submission{Kind: "chat", SessionID: f.w.SessionID, Text: "换头像"})
	sqltest.Require(f.t, err)
	f.w, err = f.store.Claim(f.ctx, "avatar", time.Minute)
	sqltest.Require(f.t, err)
}
func TestAvatarMotionCapabilities(t *testing.T) {
	f := newAvatar(t)
	id := f.candidate("one")
	var observed atomic.Int32
	f.motion(nil, nil, tools.WithAvatarModel(func(context.Context, bool, observation.Task) (string, error) { observed.Add(1); return "", nil }))
	for _, name := range []string{"avatar.create", "avatar.edit"} {
		v := f.invoke(name, name, `{"user_request":"猫"}`)
		if !strings.Contains(v, "图像生成") || !strings.Contains(v, "image_reason") || observed.Load() != 0 {
			t.Fatal(v)
		}
	}
	if v := f.selectMotion(id); !strings.Contains(v, `"share":"now"`) || !strings.Contains(v, "视频生成") {
		t.Fatal(v)
	}
	f.finishSelection(true)
	f.runMotion()
	if f.publicationCount() != 0 {
		t.Fatal("unexpected callback")
	}
	for _, tc := range []struct {
		protocol, mode string
		count          int
		share          string
	}{
		{"image_generation", media.VideoText, 0, "now"},
		{"", media.VideoFirst, 2, "after_idle"},
		{"image_generation", media.VideoReference, 2, "after_idle"},
		{"bailian-token-plan-image", media.VideoEnds, 5, "after_idle"},
	} {
		t.Run(tc.protocol+tc.mode, func(t *testing.T) {
			f := newAvatar(t)
			id := f.candidate("one")
			var count atomic.Int32
			clip := f.clip()
			v := motionProvider{mode: tc.mode, run: func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
				n := count.Add(1)
				if !strings.Contains(in.Prompt, prompts.Block("avatar/motion-formless")) || len(in.References) < 1 || in.Duration < 2 {
					t.Error("wrong prompt or reference")
				}
				if tc.mode == media.VideoEnds {
					if in.Duration != 5 || in.Ratio != "1:1" || len(in.References) != 2 || !bytes.Equal(in.References[0].Data, in.References[1].Data) {
						t.Error("incorrect endpoints")
					}
				} else if in.Duration != 5 || len(in.References) != 1 || (in.Ratio == "") != (tc.mode == media.VideoFirst) {
					t.Error("incorrect single image request")
				}
				return clip, in.Submitted(ctx, fmt.Sprint(n))
			}}
			var images artifactstools.ImageGenerator = &captureImages{protocol: tc.protocol}
			if tc.protocol == "bailian-token-plan-image" {
				images = imageFunc(func(context.Context, media.ImageRequest) ([]byte, error) { return avatarRaster(t, 2), nil })
			}
			ws, err := fileexec.Open(f.home, t.TempDir(), nil)
			sqltest.Require(t, err)
			defer ws.Close()
			f.motion(images, v, tools.WithWorkspaceFiles(ws))
			raw := f.selectMotion(id)
			if !strings.Contains(raw, `"share":"`+tc.share+`"`) || tc.mode == media.VideoText && !strings.Contains(raw, "不支持用图片") {
				t.Fatal(raw)
			}
			f.runMotion()
			if f.publicationCount() != 0 {
				t.Fatal("overtook original reply")
			}
			f.finishSelection(tc.share == "now")
			if int(count.Load()) != tc.count || f.publicationCount() != min(1, tc.count) {
				t.Fatal(count.Load(), f.publicationCount())
			}
			var got struct {
				Motion      struct{ Ready []string }
				Description string
				Images      map[string]string `json:"image_paths"`
				Videos      map[string]string `json:"video_paths"`
			}
			sqltest.Require(t, json.Unmarshal([]byte(f.invoke("get", "avatar.get", "{}")), &got))
			if got.Description == "" || got.Images["main"] == "" || len(got.Videos) < tc.count {
				t.Fatal(got)
			}
			for _, paths := range []map[string]string{got.Images, got.Videos} {
				for _, p := range paths {
					if !strings.HasPrefix(p, "workspace/avatars/") {
						t.Fatal(p)
					}
					_, err := ws.Stat(p)
					sqltest.Require(t, err)
				}
			}
			if len(got.Motion.Ready) != tc.count {
				t.Fatal(got, f.state().Job)
			}
		})
	}
}

func TestAvatarMotionPublishesIdleBeforeOtherClipsAndReusesFiles(t *testing.T) {
	f := newAvatar(t)
	id := f.candidate("first")
	other := f.candidate("second")
	clip := f.clip()
	var posts, active, pictures atomic.Int32
	idleSubmitted := make(chan struct{})
	started := make(chan struct{})
	release := make(chan struct{})
	cancelable, cancel := context.WithCancel(f.ctx)
	defer cancel()
	v := motionProvider{media.VideoEnds, func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
		if active.Add(1) > 2 {
			t.Error("unbounded video calls")
		}
		defer active.Add(-1)
		n := posts.Add(1)
		if (n == 1) != strings.Contains(in.Key, "-idle-") {
			t.Errorf("order: %d %s", n, in.Key)
		}
		if n == 1 {
			state, err := f.store.Avatar(ctx)
			if err != nil || state.Job == nil {
				t.Error("missing active avatar", err)
			} else if frame, _ := identity.Slot(state, "status.idle", "still", "light"); frame == "" || frame != state.Job.Assets.Images[data.PortraitImage] {
				t.Error("idle portrait unavailable before video")
			}
			close(idleSubmitted)
		}
		if err := in.Submitted(ctx, fmt.Sprint(n)); err != nil {
			return media.GeneratedVideo{}, err
		}
		switch n {
		case 1:
			select {
			case <-started:
			case <-ctx.Done():
				return media.GeneratedVideo{}, ctx.Err()
			}
		case 2:
			close(started)
			fallthrough
		default:
			select {
			case <-release:
			case <-ctx.Done():
				return media.GeneratedVideo{}, ctx.Err()
			}
		}
		return clip, nil
	}}
	images := imageFunc(func(ctx context.Context, in media.ImageRequest) ([]byte, error) {
		n := pictures.Add(1)
		if in.Prompt == strings.TrimSpace(prompts.Block("avatar/status-portrait")) {
			return avatarRaster(t, 20), nil
		}
		// No other image may be required to start the idle clip.
		select {
		case <-idleSubmitted:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return avatarRaster(t, uint8(n+3)), nil
	})
	f.motion(images, v)
	f.selectMotion(id)
	f.finishSelection(false)
	api := server.New(f.store, server.Config{Identity: identity.NewDocuments(f.home), AvatarAssets: identity.NewAssets(f.home)})
	type view struct {
		Videos   map[string]string `json:"videoVariants"`
		Frames   map[string]string `json:"videoStartFrames"`
		Dark     map[string]string `json:"darkmodeVideoVariants"`
		Revision int64
	}
	get := func() view {
		var result struct{ Avatar view }
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/assistant/identity", "", 200), &result))
		return result.Avatar
	}
	if len(get().Videos) != 0 {
		t.Fatal("inherited factory clips")
	}
	done := make(chan error, 1)
	go func() { done <- f.reg.Avatars.ProcessJob(cancelable, nil) }()
	deadline := time.Now().Add(10 * time.Second)
	for f.publicationCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("idle blocked", posts.Load(), f.state().Job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	first := get()
	if len(first.Videos) != 1 || !strings.Contains(first.Videos["idle"], "revision=") || !strings.Contains(first.Frames["idle"], "revision=") || len(first.Dark) != 0 {
		t.Fatal(first)
	}
	if !bytes.Equal(sqltest.PCRequest(t, api, "GET", first.Videos["idle"], "", 200), clip.Content) || !bytes.Equal(sqltest.PCRequest(t, api, "GET", first.Frames["idle"], "", 200), avatarRaster(t, 20)) {
		t.Fatal("wrong custom media")
	}
	close(release)
	sqltest.Require(t, <-done)
	end := get()
	if len(end.Videos) != 5 || len(end.Frames) != 5 || len(end.Dark) != 0 || end.Revision <= first.Revision || end.Videos["idle"] != first.Videos["idle"] || end.Frames["idle"] != first.Frames["idle"] {
		t.Fatal(first, end)
	}
	for name, path := range end.Frames {
		if len(sqltest.PCRequest(t, api, "GET", path, "", 200)) == 0 {
			t.Fatal(name)
		}
	}
	if f.publicationCount() != 1 || posts.Load() != 5 || pictures.Load() != 7 {
		t.Fatal(posts.Load(), pictures.Load())
	}
	// Claim the real publication through the assistant runner using a local
	// model. No intermediate message or extra user turn is allowed.
	var turns atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(strings.TrimSpace(prompts.Block("avatar/notice-ready")))) || bytes.Contains(body, []byte("avatar.set")) {
			t.Error("missing outcome or tools available")
		}
		turns.Add(1)
		sqltest.WriteDynamicTaskModelResult(w, "我动起来啦。")
	}))
	defer model.Close()
	rt := sqltest.NewRuntime(f.store, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, identity.NewDocuments(f.home), nil, nil)
	run, stop := context.WithCancel(f.ctx)
	defer stop()
	go func() { done <- rt.Run(run) }()
	deadline = time.Now().Add(10 * time.Second)
	for {
		m, err := f.store.Messages(f.ctx, f.w.SessionID, 10)
		sqltest.Require(t, err)
		if len(m) == 4 {
			if m[3].Text != "我动起来啦。" || len(m[2].Cards) != 1 || m[2].Cards[0].ID != id || m[2].Cards[0].Kind != "avatar_share" {
				t.Fatal(m[2])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing publication", len(m), turns.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	sqltest.Require(t, <-done)
	if turns.Load() != 1 {
		t.Fatal(turns.Load())
	}
	f.runMotion()
	f.openTurn()
	f.selectMotion(other)
	if len(get().Videos) != 0 {
		t.Fatal("mixed candidates")
	}
	f.selectMotion(id)
	f.runMotion()
	if get().Videos["idle"] != first.Videos["idle"] || posts.Load() != 5 || pictures.Load() != 7 || f.publicationCount() != 1 {
		t.Fatal("lost cached files")
	}
	var artifact string
	sqltest.Require(t, f.store.Pool.QueryRow("SELECT artifact_id FROM avatar_candidates WHERE candidate_id=?", id).Scan(&artifact))
	sqltest.Require(t, f.store.DeleteArtifact(f.ctx, f.w.SessionID, artifact))
	f.runMotion()
	if _, err := os.Stat(filepath.Join(f.home, "assets/avatar/motion", id)); !os.IsNotExist(err) || f.state().Job != nil || len(get().Videos) != 0 {
		t.Fatal("candidate files retained", err)
	}
}

func TestAvatarMotionFailuresAndRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		reason  string
		n       int
	}{
		{"quota", media.ErrVideoQuota, "quota", 1}, {"rejected", media.ErrVideoRejected, "rejected", 1}, {"timeout", context.DeadlineExceeded, "timeout", 1}, {"invalid", nil, "invalid_clip", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAvatar(t)
			id := f.candidate("one")
			clip := f.clip()
			var idle atomic.Int32
			v := motionProvider{media.VideoFirst, func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
				if strings.Contains(in.Key, "-idle-") {
					idle.Add(1)
					if tc.failure != nil {
						return media.GeneratedVideo{}, tc.failure
					}
					return media.GeneratedVideo{Content: []byte("invalid")}, in.Submitted(ctx, "invalid")
				}
				return clip, in.Submitted(ctx, "other")
			}}
			f.motion(nil, v)
			f.selectMotion(id)
			f.finishSelection(false)
			f.runMotion()
			f.runMotion()
			s := f.state()
			if s.Job.Motion.Videos[data.Idle].Reason != tc.reason || s.Job.Motion.Outcome != "failed" || int(idle.Load()) != tc.n || s.ImagePath == "" || f.publicationCount() != 1 {
				t.Fatal(s.Job)
			}
			w, err := f.store.Claim(f.ctx, "publish", time.Minute)
			sqltest.Require(t, err)
			if !w.DelegationContinuation || w.AvatarOutcome != "failed" || w.SessionID != f.w.SessionID {
				t.Fatal(w.ID, w.AvatarOutcome)
			}
			sqltest.Require(t, f.store.Finish(f.ctx, w, "没做成，静态头像可以用。", ""))
			if f.store.Finish(f.ctx, w, "重复", "") == nil {
				t.Fatal("accepted duplicate")
			}
			m, err := f.store.Messages(f.ctx, w.SessionID, 10)
			sqltest.Require(t, err)
			if len(m) != 4 || len(m[2].Cards) != 1 || m[2].Cards[0].Kind != "avatar_share" {
				t.Fatal(m)
			}
		})
	}
}

func TestAvatarMotionResumePollAndThrottle(t *testing.T) {
	f := newAvatar(t)
	id := f.candidate("one")
	clip := f.clip()
	var posts, polls atomic.Int32
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	v := motionProvider{media.VideoFirst, func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
		if !strings.Contains(in.Key, "-idle-") {
			return media.GeneratedVideo{}, media.ErrVideoRejected
		}
		if in.TaskID != "" {
			if in.TaskID != "task" || in.Submitted != nil || len(in.References) > 0 {
				t.Error("wrong poll")
			}
			if polls.Add(1) == 1 {
				return media.GeneratedVideo{}, media.ErrVideoLimited
			}
			return clip, nil
		}
		if posts.Add(1) == 1 {
			return media.GeneratedVideo{}, media.ErrVideoLimited
		}
		if err := in.Submitted(ctx, "task"); err != nil {
			return media.GeneratedVideo{}, err
		}
		stop()
		return media.GeneratedVideo{}, ctx.Err()
	}}
	f.motion(nil, v)
	f.selectMotion(id)
	f.finishSelection(false)
	clearBackoff := func() {
		_, err := f.store.Pool.Exec("UPDATE avatar_job SET next_attempt_at=NULL")
		sqltest.Require(t, err)
	}
	f.runMotion()
	f.runMotion()
	if s := f.state(); s.Job.RetryAt <= time.Now().Unix() || s.Job.Motion.Videos[data.Waking].Attempts > 0 || posts.Load() != 1 {
		t.Fatal(s.Job)
	}
	clearBackoff()
	if err := f.reg.Avatars.ProcessJob(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if f.state().Job.Motion.Videos[data.Idle].TaskID != "task" {
		t.Fatal("lost task")
	}
	f.store.Close()
	var err error
	files := f.store.Files
	f.store, err = sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	f.store.Files = files
	defer f.store.Close()
	sqltest.Require(t, f.store.Migrate(f.ctx))
	f.motion(nil, v)
	f.runMotion()
	f.runMotion()
	if polls.Load() != 1 || f.state().Job.RetryAt <= time.Now().Unix() {
		t.Fatal("polled through backoff")
	}
	clearBackoff()
	f.runMotion()
	if s := f.state(); posts.Load() != 2 || polls.Load() != 2 || s.Job.Motion.Outcome != "ready" || s.Job.Motion.Videos[data.Milestone].Reason != "rejected" || s.Job.Assets.Light[data.Waking].Video != "" || f.publicationCount() != 1 {
		t.Fatal(posts.Load(), polls.Load(), s.Job)
	}
}

func TestAvatarMotionInvalidation(t *testing.T) {
	for _, action := range []string{"switch", "clear", "upload", "queued"} {
		t.Run(action, func(t *testing.T) {
			f := newAvatar(t)
			id := f.candidate("one")
			other := f.candidate("two")
			clip := f.clip()
			started := make(chan struct{}, 2)
			v := motionProvider{media.VideoReference, func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
				if err := in.Submitted(ctx, "accepted"); err != nil {
					return media.GeneratedVideo{}, err
				}
				if action == "queued" {
					return clip, nil
				}
				started <- struct{}{}
				<-ctx.Done()
				return media.GeneratedVideo{}, ctx.Err()
			}}
			f.motion(nil, v)
			f.selectMotion(id)
			f.finishSelection(false)
			if action == "queued" {
				f.runMotion()
				w, err := f.store.Claim(f.ctx, "message", time.Minute)
				sqltest.Require(t, err)
				path := f.state().ImagePath
				_, err = f.store.UpdateAvatar(f.ctx, data.AvatarUpdate{ImagePath: &path})
				sqltest.Require(t, err)
				sqltest.Require(t, f.store.Finish(f.ctx, w, "旧头像", ""))
				m, err := f.store.Messages(f.ctx, w.SessionID, 10)
				sqltest.Require(t, err)
				if len(m) != 2 {
					t.Fatal(m)
				}
				return
			}
			run, cancel := context.WithCancel(f.ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- f.reg.Avatars.ProcessJob(run, nil) }()
			select {
			case <-started:
			case <-time.After(4 * time.Second):
				t.Fatal("no submission")
			}
			switch action {
			case "switch":
				f.openTurn()
				f.selectMotion(other)
			case "clear":
				f.openTurn()
				f.read("clear", "avatar.clear", "{}")
			case "upload":
				path := f.state().ImagePath
				_, err := f.store.UpdateAvatar(f.ctx, data.AvatarUpdate{ImagePath: &path})
				sqltest.Require(t, err)
			}
			if err := <-done; !errors.Is(err, record.ErrConflict) || f.publicationCount() != 0 {
				t.Fatal(err)
			}
		})
	}
}

func TestAvatarMotionInvalidFrameAndExplicitBackfill(t *testing.T) {
	f := newAvatar(t)
	id := f.candidate("one")
	clip := f.clip()
	var calls, frames, pictures atomic.Int32
	images := imageFunc(func(context.Context, media.ImageRequest) ([]byte, error) {
		pictures.Add(1)
		return avatarRaster(t, 2), nil
	})
	v := motionProvider{media.VideoEnds, func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
		return clip, in.Submitted(ctx, fmt.Sprint(calls.Add(1)))
	}}
	var wide bytes.Buffer
	sqltest.Require(t, png.Encode(&wide, image.NewGray(image.Rect(0, 0, 16, 8))))
	first := tools.WithAvatarFrame(func(context.Context, []byte) ([]byte, error) {
		if frames.Add(1) == 1 {
			return wide.Bytes(), nil
		}
		return avatarRaster(t, 1), nil
	})
	f.motion(images, v, first)
	f.selectMotion(id)
	f.runMotion()
	f.finishSelection(false)
	if calls.Load() != 5 || frames.Load() != 5 || pictures.Load() != 7 || f.publicationCount() != 1 {
		t.Fatal("budget", calls.Load(), frames.Load(), pictures.Load())
	}
	var missing int
	for _, file := range f.state().Job.Assets.Light {
		if file.Video == "" {
			missing++
		}
	}
	if missing != 1 {
		t.Fatal("expected one remaining state", missing)
	}
	w, err := f.store.Claim(f.ctx, "avatar", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, f.store.Finish(f.ctx, w, "动起来了", ""))
	f.openTurn()
	f.selectMotion(id)
	f.runMotion()
	f.selectMotion(id)
	f.runMotion()
	if calls.Load() != 6 || pictures.Load() != 7 || f.publicationCount() != 1 {
		t.Fatal("repeated completed work", calls.Load(), pictures.Load())
	}
	f.finishSelection(false)
}
