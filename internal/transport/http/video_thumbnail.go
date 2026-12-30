package http

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	artifactsapi "github.com/dearsprout/sprout/internal/features/artifacts/api"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

// Parse fixed-point seconds as tenths, keeping validation and cache keys exact.
func thumbnailTime(raw string) (int, bool) {
	sec, fraction, ok := strings.Cut(raw, ".")
	if !ok || len(fraction) != 1 || fraction[0] < '0' || fraction[0] > '9' {
		return 0, false
	}
	whole, err := strconv.ParseUint(sec, 10, 32)
	if err != nil || whole > 7200 {
		return 0, false
	}
	value := int(whole)*10 + int(fraction[0]-'0')
	return value, value <= 72000
}

// Returning false requests the ordinary stored cover, including its existing
// not-found behavior if neither representation is available.
func (a *artifactRoutes) timedThumbnail(w http.ResponseWriter, r *http.Request, session, id string) bool {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, 400, "invalid thumbnail query")
		return true
	}
	if !values.Has("time") {
		return false
	}
	item, err := a.store.Artifact(r.Context(), session, id)
	if err != nil {
		a.fail(w, r, err)
		return true
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		writeError(w, http.StatusGone, "artifact deleted")
		return true
	}
	tenths, ok := thumbnailTime(values.Get("time"))
	if !ok || len(values["time"]) != 1 || item.MediaType != artifactsdata.VideoMediaType || (item.DurationMS > 0 && int64(tenths)*100 > item.DurationMS) {
		writeError(w, http.StatusBadRequest, "invalid video thumbnail time")
		return true
	}
	reader, ok := a.store.(artifactsapi.FrameReader)
	if !ok {
		return false
	}
	frame, err := a.videoThumbnails.Get(r.Context(), reader, session, item, tenths)
	if errors.Is(err, artifactsdata.ErrFileMissing) {
		a.fail(w, r, err)
		return true
	}
	if errors.Is(err, media.ErrVideoTime) {
		writeError(w, http.StatusBadRequest, "invalid video thumbnail time")
		return true
	}
	if r.Context().Err() != nil {
		return true
	}
	if err != nil || len(frame.PNG) == 0 {
		return false
	}
	artifactHeaders(w, r, item, true, frame.ETag)
	http.ServeContent(w, r, item.Name, item.ModifiedAt, bytes.NewReader(frame.PNG))
	return true
}
