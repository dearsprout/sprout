package http

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/dearsprout/sprout/internal/features/identity"
)

func TestDefaultAvatarMediaRoutes(t *testing.T) {
	home := t.TempDir()
	assets := identity.NewAssets(home)
	store := &appearanceTestStore{}
	h := newTestServer(store, Config{Identity: identity.NewDocuments(home), AvatarAssets: assets})
	request := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("GET", "/api/v1/assistant/identity", nil)
	var info identityView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil {
		t.Fatal(w.Code, w.Body)
	}
	if info.Avatar.Image == "" || info.Avatar.DarkmodeImage == "" || info.Avatar.Variants == nil || len(info.Avatar.VideoVariants) != 5 || len(info.Avatar.DarkmodeVideoVariants) != 5 {
		t.Fatal("missing default URLs", info)
	}
	for _, url := range []string{info.Avatar.Image, info.Avatar.DarkmodeImage, info.Avatar.Variants.Working.Image, info.Avatar.Variants.Working.DarkmodeImage} {
		if w := request("GET", url+"&size=160", nil); w.Code != 200 || w.Header().Get("Cache-Control") != immutableMedia || w.Header().Get("Content-Type") != "image/png" {
			t.Fatal(url, w.Code)
		}
	}
	for _, item := range identity.Defaults().Assets {
		url := avatarMediaURL(item.Asset, item.Part, item.Appearance, identity.DefaultPath(item.Asset, item.Part, item.Appearance), 0)
		full := request("GET", url, nil)
		file, _, err := assets.OpenMedia(identity.DefaultPath(item.Asset, item.Part, item.Appearance))
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(file)
		file.Close()
		if full.Code != 200 || full.Header().Get("Cache-Control") != immutableMedia || !bytes.Equal(full.Body.Bytes(), data) {
			t.Fatal("wrong slot", url, full.Code)
		}
		if full.Header().Get("X-Avatar-Appearance") != item.Appearance {
			t.Fatal("appearance", url)
		}
		if w := request("HEAD", url, nil); w.Code != 200 || w.Body.Len() != 0 {
			t.Fatal("HEAD", url, w.Code)
		}
		if w := request("GET", url, map[string]string{"If-None-Match": full.Header().Get("ETag")}); w.Code != 304 {
			t.Fatal("validator", url, w.Code)
		}
		if w := request("GET", url, map[string]string{"Range": "bytes=0-31"}); w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[:32]) {
			t.Fatal("range", url, w.Code)
		}
	}
	for path, code := range map[string]int{
		"/api/avatar/media?asset=status.working&part=video&appearance=light":                    404,
		"/api/v1/assistant/avatar/media?part=video&appearance=light":                            400,
		"/api/v1/assistant/avatar/media?asset=unknown&part=still&appearance=light":              404,
		"/api/v1/assistant/avatar/media?asset=status.idle&part=video&appearance=alpha":          404,
		"/api/v1/assistant/avatar/media?asset=status.idle&part=video&appearance=light&size=160": 400,
	} {
		if w := request("GET", path, nil); w.Code != code {
			t.Fatal(path, w.Code)
		}
	}
	for _, path := range []string{"/api/v1/assistant/avatar/image", "/api/v1/assistant/avatar/image?revision=0", "/api/v1/assistant/avatar/media?asset=status.idle&part=video&appearance=light"} {
		latest := request("GET", path, nil)
		if latest.Code != 200 || latest.Header().Get("Cache-Control") != revalidateMedia || latest.Header().Get("ETag") == "" {
			t.Fatal(path, latest.Header())
		}
	}
	store.avatar.Revision++
	for _, path := range []string{info.Avatar.Image, info.Avatar.Variants.Working.Image, info.Avatar.VideoVariants["idle"]} {
		if w := request("GET", path, map[string]string{"If-None-Match": "*"}); w.Code != 404 || w.Header().Get("Cache-Control") == immutableMedia {
			t.Fatal("stale avatar", path, w.Code)
		}
	}
	store.avatar = identitydata.AvatarState{ImagePath: "assets/avatar/custom.png", Revision: 1}
	if w := request("GET", info.Avatar.VideoVariants["idle"], nil); w.Code != 404 {
		t.Fatal("stale default video exposed for custom avatar")
	}
}

func TestAvatarResetFormClearsWorkingOverrides(t *testing.T) {
	a := &identityRoutes{avatarMedia: identity.NewAssets(t.TempDir())}
	update, err := a.avatarUpdate(map[string][]byte{"removeImage": []byte("true")})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*string{update.ActiveStem, update.ImagePath, update.DarkmodeImagePath, update.WorkingImagePath, update.WorkingDarkmodeImagePath} {
		if p == nil || *p != "" {
			t.Fatal("partial reset")
		}
	}
}

func TestCustomMotionURLsIdentifyFilesIndependently(t *testing.T) {
	a := identitydata.AvatarState{ImagePath: "a.png", Revision: 1, Job: &identitydata.AvatarJob{CandidateID: "a"}}
	idle := &a.Job.Assets.Light[identitydata.Idle]
	*idle = identitydata.MotionFile{Video: "one.mp4", Frame: "one.png"}
	first := showAvatar(a)
	a.Revision++
	a.Job.Assets.Light[identitydata.Waking] = identitydata.MotionFile{Video: "two.mp4", Frame: "one.png"}
	next := showAvatar(a)
	if first.VideoVariants["idle"] == "" || first.VideoStartFrames["idle"] == "" || first.VideoVariants["idle"] != next.VideoVariants["idle"] || first.VideoStartFrames["idle"] != next.VideoStartFrames["idle"] {
		t.Fatal("new status restarted idle")
	}
	idle.Video = "changed.mp4"
	next = showAvatar(a)
	if first.VideoVariants["idle"] == next.VideoVariants["idle"] || first.VideoStartFrames["idle"] != next.VideoStartFrames["idle"] {
		t.Fatal("video and frame versions coupled")
	}
	idle.Frame = "changed.png"
	changed := showAvatar(a)
	if changed.VideoVariants["idle"] != next.VideoVariants["idle"] || changed.VideoStartFrames["idle"] == next.VideoStartFrames["idle"] {
		t.Fatal("new frame reused old address")
	}
	a.Job.CandidateID = "b"
	other := showAvatar(a)
	if changed.VideoVariants["idle"] == other.VideoVariants["idle"] || changed.VideoStartFrames["idle"] == other.VideoStartFrames["idle"] || len(other.DarkmodeVideoVariants) != 0 {
		t.Fatal("mixed candidate or appearance")
	}
}
