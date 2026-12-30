package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/shared/media"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestAvatarMotionFrameSources(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		fallback bool
	}{
		{media.VideoEnds, false}, {media.VideoEnds, true},
		{media.VideoFirst, false}, {media.VideoReference, false},
	} {
		t.Run(fmt.Sprintf("%s/fallback=%t", tc.mode, tc.fallback), func(t *testing.T) {
			f := newAvatar(t)
			id := f.candidate("one")
			clip := f.clip()
			main, portrait := avatarRaster(t, 1), avatarRaster(t, 2)
			if tc.fallback {
				portrait = main
			}
			art := map[string][]byte{
				"portrait": portrait, "waking": avatarRaster(t, 3), "working-formless": avatarRaster(t, 4),
				"making": avatarRaster(t, 5), "milestone": avatarRaster(t, 6), "dark": avatarRaster(t, 7), "working-dark": avatarRaster(t, 8),
			}
			var pictures, posts, checked atomic.Int32
			images := imageFunc(func(_ context.Context, in media.ImageRequest) ([]byte, error) {
				pictures.Add(1)
				for name, body := range art {
					if in.Prompt != strings.TrimSpace(prompts.Block("avatar/status-"+name)) {
						continue
					}
					base := main
					switch name {
					case "portrait", "waking":
						if tc.fallback {
							return nil, media.ErrImageRejected
						}
					case "dark":
						base = portrait
					case "working-dark":
						base = art["working-formless"]
					case "milestone":
						if tc.mode != media.VideoEnds {
							t.Error("unused final image requested")
						}
					}
					if len(in.References) != 1 || !bytes.Equal(in.References[0].Data, base) {
						t.Error("wrong image source", name)
					}
					return body, nil
				}
				t.Error("unexpected image request")
				return nil, media.ErrImageRejected
			})
			want := map[string][]byte{"idle": portrait, "waking": art["waking"], "working": art["working-formless"], "making_something": art["making"], "milestone_level_up": portrait}
			if tc.fallback {
				delete(want, "waking")
			}
			v := motionProvider{tc.mode, func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
				n := posts.Add(1)
				name := strings.Split(in.Key, "-")[1]
				frame := want[name]
				if n == 1 && name != "idle" || frame == nil || len(in.References) == 0 || !bytes.Equal(in.References[0].Data, frame) {
					t.Error("wrong first frame or order", name, n)
				}
				if tc.mode == media.VideoEnds {
					last := frame
					if name == "milestone_level_up" {
						last = art["milestone"]
					}
					if len(in.References) != 2 || !bytes.Equal(in.References[1].Data, last) {
						t.Error("wrong last frame", name)
					}
				} else if len(in.References) != 1 {
					t.Error("unexpected reference", name)
				}
				return clip, in.Submitted(ctx, name)
			}}
			f.motion(images, v, tools.WithAvatarModel(func(ctx context.Context, check bool, task observation.Task) (string, error) {
				if check && (strings.Contains(task.Input[0].Text(), "<kind>portrait</kind>") || strings.Contains(task.Input[0].Text(), "<kind>waking</kind>")) {
					checked.Add(1)
				}
				return avatarObserver(ctx, check, task)
			}))
			f.selectMotion(id)
			f.runMotion()
			if int(posts.Load()) != len(want) || pictures.Load() > 7 || (!tc.fallback && checked.Load() != 2) {
				t.Fatal(posts.Load(), pictures.Load(), checked.Load())
			}
			if tc.fallback && f.state().Job.Motion.Videos[data.Waking].Reason != "rejected" {
				t.Fatal("waking failure missing")
			}
			api := server.New(f.store, server.Config{Identity: identity.NewDocuments(f.home), AvatarAssets: identity.NewAssets(f.home)})
			var out struct {
				Avatar struct {
					Image, DarkmodeImage string
					Frames               map[string]string `json:"videoStartFrames"`
				}
			}
			get := func(path string) []byte { t.Helper(); return sqltest.PCRequest(t, api, "GET", path, "", 200) }
			sqltest.Require(t, json.Unmarshal(get("/api/v1/assistant/identity"), &out))
			if !bytes.Equal(get(out.Avatar.Image), main) || !bytes.Equal(get(out.Avatar.DarkmodeImage), art["dark"]) || len(out.Avatar.Frames) != len(want) {
				t.Fatal(out)
			}
			for name, frame := range want {
				if !bytes.Equal(get(out.Avatar.Frames[name]), frame) {
					t.Error("wrong published frame", name)
				}
			}
		})
	}
}
