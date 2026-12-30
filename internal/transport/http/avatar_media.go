package http

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	pathpkg "path"
	"strconv"
	"strings"

	"github.com/dearsprout/sprout/internal/features/identity"
)

func avatarURL(route, path string, revision int64, q url.Values) string {
	q.Set("revision", strconv.FormatInt(revision, 10))
	// The database revision alone cannot distinguish built-in assets across builds.
	if digest := bundledAvatarDigest(path); digest != "" {
		q.Set("v", digest)
	}
	return "/api/v1/assistant/avatar/" + route + "?" + q.Encode()
}

func avatarMediaURL(asset, part, appearance, path string, revision int64) string {
	return avatarURL("media", path, revision, url.Values{"asset": {asset}, "part": {part}, "appearance": {appearance}})
}

// Keep already playing files stable while other slots advance the identity
// revision. Use a positive JS-safe integer for clients parsing URL revisions.
func mediaRevision(avatar identitydata.AvatarState, path string) int64 {
	if avatar.ImagePath == "" || avatar.Job == nil {
		return avatar.Revision
	}
	sum := sha256.Sum256([]byte(avatar.Job.CandidateID + "\x00" + avatar.ImagePath + "\x00" + path))
	return int64(binary.BigEndian.Uint64(sum[:])>>12) + 1
}

func avatarVideoURLs(avatar identitydata.AvatarState, appearance string) map[string]string {
	result := map[string]string{}
	for _, item := range identity.Defaults().Assets {
		if item.Part == "video" && item.Appearance == appearance {
			if path, actual := identity.Slot(avatar, item.Asset, "video", appearance); path != "" && actual == appearance {
				result[strings.TrimPrefix(item.Asset, "status.")] = avatarMediaURL(item.Asset, "video", appearance, path, mediaRevision(avatar, path))
			}
		}
	}
	return result
}

func avatarFrameURLs(avatar identitydata.AvatarState) map[string]string {
	result := map[string]string{}
	for _, name := range identitydata.VideoNames() {
		asset := "status." + name
		if name != "idle" {
			if path, _ := identity.Slot(avatar, asset, "video", "light"); path == "" {
				continue
			}
		}
		if path, _ := identity.Slot(avatar, asset, "still", "light"); path != "" {
			result[name] = avatarMediaURL(asset, "still", "light", path, mediaRevision(avatar, path))
		}
	}
	return result
}

func bundledAvatarDigest(path string) string {
	if !strings.HasPrefix(path, "assets/avatar/reference/") {
		return ""
	}
	for _, item := range identity.Defaults().Assets {
		if path == "assets/avatar/reference/"+item.File {
			return item.SHA256
		}
	}
	return ""
}

// A stale version must never serve a different file under the same URL.
func avatarValidator(w http.ResponseWriter, r *http.Request, path string, revision int64) (tag, cache string, ok bool) {
	q := r.URL.Query()
	digest := bundledAvatarDigest(path)
	if q.Has("revision") && (len(q["revision"]) != 1 || q.Get("revision") != strconv.FormatInt(revision, 10)) ||
		q.Has("v") && (len(q["v"]) != 1 || q.Get("v") != digest) {
		writeError(w, 404, "not_found")
		return "", "", false
	}
	cache = revalidateMedia
	bound := digest != "" && q.Has("v")
	if digest == "" {
		// Both uploaded images and generated motion files are named for
		// their content. Keep unrecognized paths on the revalidation path.
		name, _, _ := strings.Cut(pathpkg.Base(path), ".")
		if raw, err := hex.DecodeString(name); err == nil && len(raw) == sha256.Size {
			digest, bound = name, true
		} else {
			digest = fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
		}
	}
	if q.Has("revision") && bound {
		cache = immutableMedia
	}
	return fmt.Sprintf(`"avatar-%d-%s"`, revision, digest), cache, true
}

func (a *identityRoutes) avatarMediaSlot(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	asset, part, appearance := q.Get("asset"), q.Get("part"), q.Get("appearance")
	validAsset := asset == "portrait.base"
	for _, entry := range identity.Defaults().Assets {
		validAsset = validAsset || entry.Asset == asset
	}
	if asset == "" || (part != "still" && part != "video") || (appearance != "light" && appearance != "dark" && appearance != "alpha") ||
		(q.Get("switch") != "" && q.Get("switch") != "immediate" && q.Get("switch") != "display") {
		writeError(w, 400, "invalid_query")
		return
	}
	// No generation/transcoding queue is implemented by this read-only endpoint.
	// Reject these options explicitly instead of silently returning the wrong bytes.
	if q.Has("p") || q.Has("rendition") || (part == "video" && q.Has("size")) {
		writeError(w, 400, "invalid_query")
		return
	}
	if !validAsset || (asset == "portrait.base" && part == "video") {
		writeError(w, 404, "unknown_asset")
		return
	}
	avatar, err := a.store.Avatar(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	path, actual := identity.Slot(avatar, asset, part, appearance)
	w.Header().Set("X-Avatar-Asset", asset)
	w.Header().Set("X-Avatar-Part", part)
	w.Header().Set("X-Avatar-Appearance", actual)
	w.Header().Set("X-Avatar-Revision", strconv.FormatInt(avatar.Revision, 10))
	if actual != appearance {
		w.Header().Set("X-Avatar-Status", "unavailable")
	}
	if path == "" {
		w.Header().Set("X-Avatar-Status", "unavailable")
		writeError(w, 404, "not_ready")
		return
	}
	if part == "still" {
		a.serveAvatarFile(w, r, path, mediaRevision(avatar, path))
		return
	}
	tag, cache, ok := avatarValidator(w, r, path, mediaRevision(avatar, path))
	if !ok {
		return
	}
	a.serveAvatarMedia(w, r, path, tag, cache)
}

func (a *identityRoutes) serveAvatarMedia(w http.ResponseWriter, r *http.Request, path, tag, cache string) {
	file, mime, err := a.avatarMedia.OpenMedia(path)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, 404, "not_found")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("ETag", tag)
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}
