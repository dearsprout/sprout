package http

import (
	"net/http"
	"net/url"

	data "github.com/dearsprout/sprout/internal/features/identity/contract"
)

type candidateState struct {
	State string `json:"state"`
	Video string `json:"video"`
	Still string `json:"still"`
}

func (a *identityRoutes) candidateMotion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("candidateId")
	assets, err := a.store.CandidateAvatarAssets(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	states := make([]candidateState, 0, data.VideoCount)
	names := data.VideoNames()
	for _, i := range [...]int{data.Idle, data.Working, data.Making, data.Waking, data.Milestone} {
		file := assets.Light[i]
		video, still := a.avatarMedia.CandidateDigests(id, file)
		if video == "" || !a.availableMedia(file.Video) || !a.availableMedia(file.Frame) {
			continue
		}
		base := "/api/v1/assistant/avatar/candidates/" + url.PathEscape(id) + "/media?state=" + names[i]
		states = append(states, candidateState{
			State: names[i],
			Video: base + "&part=video&v=" + video,
			Still: base + "&part=still&v=" + still,
		})
	}
	writeJSON(w, http.StatusOK, struct {
		ID     string           `json:"candidateId"`
		States []candidateState `json:"states"`
	}{id, states})
}

func (a *identityRoutes) availableMedia(path string) bool {
	file, _, err := a.avatarMedia.OpenMedia(path)
	if err != nil {
		return false
	}
	file.Close()
	return true
}

func (a *identityRoutes) candidateMedia(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("candidateId")
	q, err := url.ParseQuery(r.URL.RawQuery)
	part := q.Get("part")
	if err != nil || len(q["state"]) != 1 || len(q["part"]) != 1 || (part != "video" && part != "still") {
		writeError(w, 404, "not_found")
		return
	}
	assets, err := a.store.CandidateAvatarAssets(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var clip data.MotionFile
	for i, name := range data.VideoNames() {
		if q.Get("state") == name {
			clip = assets.Light[i]
			break
		}
	}
	video, still := a.avatarMedia.CandidateDigests(id, clip)
	path, digest := clip.Video, video
	if part == "still" {
		path, digest = clip.Frame, still
	}
	if digest == "" || q.Has("v") && (len(q["v"]) != 1 || q.Get("v") != digest) {
		writeError(w, 404, "not_found")
		return
	}
	cache := revalidateMedia
	if q.Has("v") {
		cache = immutableMedia
	}
	a.serveAvatarMedia(w, r, path, `"avatar-`+digest+`"`, cache)
}
