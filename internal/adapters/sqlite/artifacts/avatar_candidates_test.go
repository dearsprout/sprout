package artifacts_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestAvatarCandidateMotionRoutes(t *testing.T) {
	f := newAvatar(t)
	id, other := f.candidate("one"), f.candidate("two")
	assets := identity.NewAssets(f.home)
	api := server.New(f.store, server.Config{Identity: identity.NewDocuments(f.home), AvatarAssets: assets})
	base := "/api/v1/assistant/avatar/candidates/" + id
	list := base + "/motion"
	request := func(method, path, key, value string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, nil)
		if key == "Host" {
			r.Host = value
		} else if key != "" {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	request("GET", "/api/v1/assistant/avatar/candidates/missing/motion", "", "", 404)
	if got := request("GET", list, "", "", 200); !strings.Contains(got.Body.String(), `"states":[]`) {
		t.Fatal(got.Body)
	}
	f.motion(nil, nil)
	f.selectMotion(id)
	state := f.state()
	body, frame := f.clip().Content, avatarRaster(t, 31)
	video, err := assets.SaveMotion(id, body, true)
	sqltest.Require(t, err)
	still, err := assets.SaveMotion(id, frame, false)
	sqltest.Require(t, err)
	for i := range state.Job.Assets.Light {
		state.Job.Assets.Light[i] = data.MotionFile{Video: video, Frame: still}
	}
	state.Job.Assets.Light[data.Working].Frame = state.ImagePath
	_, err = f.store.AdvanceAvatarJob(f.ctx, *state.Job, data.AvatarUpdate{MediaChanged: true})
	sqltest.Require(t, err)
	f.selectMotion(other)
	var got struct {
		ID     string `json:"candidateId"`
		States []struct{ State, Video, Still string }
	}
	sqltest.Require(t, json.Unmarshal(request("GET", list, "", "", 200).Body.Bytes(), &got))
	if got.ID != id || len(got.States) != 5 {
		t.Fatal(got)
	}
	for i, name := range []string{"idle", "working", "making_something", "waking", "milestone_level_up"} {
		if got.States[i].State != name {
			t.Fatal(got)
		}
	}
	for _, path := range []string{list, got.States[0].Video, got.States[0].Still} {
		request("GET", path, "Origin", "https://foreign.example", 403)
		request("HEAD", path, "Sec-Fetch-Site", "cross-site", 403)
		request("GET", path, "Host", "foreign.example", 403)
	}
	for _, tc := range []struct {
		url, part string
		content   []byte
	}{
		{got.States[0].Video, "video", body}, {got.States[0].Still, "still", frame},
	} {
		path := base + "/media?state=idle&part=" + tc.part
		if tc.url != fmt.Sprintf("%s&v=%x", path, sha256.Sum256(tc.content)) {
			t.Fatal(tc.url)
		}
		full := request("GET", tc.url, "", "", 200)
		tag := full.Header().Get("ETag")
		if tag == "" || !bytes.Equal(full.Body.Bytes(), tc.content) || full.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
			t.Fatal(full.Header())
		}
		if w := request("HEAD", tc.url, "", "", 200); w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
			t.Fatal(w.Header())
		}
		request("GET", tc.url, "If-None-Match", tag, 304)
		if w := request("GET", tc.url, "Range", "bytes=2-11", 206); !bytes.Equal(w.Body.Bytes(), tc.content[2:12]) {
			t.Fatal("range")
		}
		request("GET", tc.url, "Range", "bytes=999999999-", 416)
		if w := request("GET", path, "", "", 200); w.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatal(w.Header())
		}
		request("GET", tc.url+"a", "If-None-Match", tag, 404)
		request("HEAD", tc.url+"&v=wrong", "", "", 404)
		request("GET", strings.Replace(tc.url, id, other, 1), "", "", 404)
	}
	request("GET", base+"/media?part=video&state=..%2Fworking", "", "", 404)
	request("GET", base+"/media?state=idle&part=..%2Fvideo", "", "", 404)
	request("GET", base+"/media?state=idle&state=working&part=video", "", "", 404)
	foreign, err := assets.SaveMotion(other, body, true)
	sqltest.Require(t, err)
	for _, bad := range []string{foreign, strings.Replace(foreign, other, id+"/../"+other, 1), state.ImagePath} {
		_, err = f.store.Pool.ExecContext(f.ctx, `UPDATE avatar_motion_plans SET assets_json=json_set(assets_json,'$.Light[0].Video',?) WHERE candidate_id=?`, bad, id)
		sqltest.Require(t, err)
		request("GET", got.States[0].Video, "", "", 404)
		request("GET", got.States[0].Still, "", "", 404)
		if w := request("GET", list, "", "", 200); strings.Contains(w.Body.String(), `"idle"`) {
			t.Fatal("unsafe entry")
		}
	}
	artifact, err := f.store.ArtifactIDByPath(f.ctx, f.w.SessionID, "avatar/"+id+".png")
	sqltest.Require(t, err)
	sqltest.Require(t, f.store.DeleteArtifact(f.ctx, f.w.SessionID, artifact))
	request("GET", list, "", "", 404)
	request("GET", got.States[1].Video, "", "", 404)
	request("HEAD", got.States[1].Still, "", "", 404)
}
