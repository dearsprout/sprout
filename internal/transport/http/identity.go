package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/features/identity"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var themeColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type identityView struct {
	identitydata.Profile
	Avatar avatarView `json:"avatar"`
}

type avatarView struct {
	ActiveStem             string              `json:"activeStem,omitempty"`
	Image                  string              `json:"image,omitempty"`
	DarkmodeImage          string              `json:"darkmodeImage,omitempty"`
	ChatThemeColor         *string             `json:"chatThemeColor,omitempty"`
	ChatThemeColorOverride *string             `json:"chatThemeColorOverride,omitempty"`
	Revision               int64               `json:"revision"`
	UpdatedAtMS            int64               `json:"updatedAtMs"`
	Variants               *avatarVariantsView `json:"variants,omitempty"`
	VideoVariants          map[string]string   `json:"videoVariants,omitempty"`
	DarkmodeVideoVariants  map[string]string   `json:"darkmodeVideoVariants,omitempty"`
	VideoStartFrames       map[string]string   `json:"videoStartFrames,omitempty"`
}

func (a *identityRoutes) registerIdentity(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/assistant/identity", a.getIdentity)
	mux.HandleFunc("PUT /api/v1/assistant/identity", a.updateIdentity)
	mux.HandleFunc("PUT /api/v1/assistant/avatar", a.updateAvatar)
	mux.HandleFunc("GET /api/v1/assistant/identity/events", a.identityEvents)
	mux.HandleFunc("GET /api/v1/assistant/avatar/image", a.avatarImage)
	mux.HandleFunc("GET /api/v1/assistant/avatar/media", a.avatarMediaSlot)
	mux.HandleFunc("GET /api/v1/assistant/avatar/candidates/{candidateId}/motion", a.candidateMotion)
	mux.HandleFunc("GET /api/v1/assistant/avatar/candidates/{candidateId}/media", a.candidateMedia)
	a.registerWorkingAvatar(mux)
}

func (a *identityRoutes) currentIdentity(ctx context.Context) (identityView, error) {
	p, err := a.identity.Read()
	if err != nil {
		return identityView{}, err
	}
	avatar, err := a.store.Avatar(ctx)
	if err != nil {
		return identityView{}, err
	}
	return presentIdentity(p, avatar), nil
}

func presentIdentity(profile identitydata.Profile, avatar identitydata.AvatarState) identityView {
	return identityView{Profile: profile, Avatar: showAvatar(avatar)}
}

func showAvatar(avatar identitydata.AvatarState) avatarView {
	raw := avatar
	avatar = identity.ResolveAvatar(avatar)
	v := avatarView{
		ActiveStem: avatar.ActiveStem, Revision: avatar.Revision, UpdatedAtMS: avatar.UpdatedAtMS,
		ChatThemeColor: avatar.ChatThemeColor, ChatThemeColorOverride: avatar.ChatThemeColorOverride,
		Variants: workingAvatarVariant(avatar),
	}
	if avatar.ImagePath != "" {
		v.Image = avatarURL("image", avatar.ImagePath, avatar.Revision, url.Values{"appearance": {"light"}})
	}
	if avatar.DarkmodeImagePath != nil && *avatar.DarkmodeImagePath != "" {
		v.DarkmodeImage = avatarURL("image", *avatar.DarkmodeImagePath, avatar.Revision, url.Values{"appearance": {"dark"}})
	}
	v.VideoVariants = avatarVideoURLs(raw, "light")
	v.DarkmodeVideoVariants = avatarVideoURLs(raw, "dark")
	v.VideoStartFrames = avatarFrameURLs(raw)
	return v
}

func (a *identityRoutes) getIdentity(w http.ResponseWriter, r *http.Request) {
	p, err := a.currentIdentity(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *identityRoutes) updateIdentity(w http.ResponseWriter, r *http.Request) {
	var update identity.Update
	if readJSON(w, r, &update) {
		a.saveIdentity(w, r, update)
	}
}

func (a *identityRoutes) saveIdentity(w http.ResponseWriter, r *http.Request, update identity.Update) {
	avatar, err := a.store.Avatar(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p, err := a.identity.Update(update)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, presentIdentity(p, avatar))
}

func (a *identityRoutes) updateAvatar(w http.ResponseWriter, r *http.Request) {
	form, err := readAvatarForm(w, r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p, err := a.identity.Read()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	update, err := a.avatarUpdate(form)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	avatar, err := a.store.UpdateAvatar(r.Context(), update)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, presentIdentity(p, avatar))
}

func readAvatarForm(w http.ResponseWriter, r *http.Request) (map[string][]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 2*identity.MaxImageSize+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, fmt.Errorf("%w: expected a multipart form", recorderr.ErrInvalid)
	}
	form := make(map[string][]byte)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return form, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid avatar form", recorderr.ErrInvalid)
		}
		name := part.FormName()
		limit := int64(16)
		switch name {
		case "image", "darkmodeImage":
			limit = identity.MaxImageSize
		case "chatThemeColorOverride", "removeImage", "removeDarkmodeImage":
		default:
			return nil, fmt.Errorf("%w: unknown avatar form field", recorderr.ErrInvalid)
		}
		if _, exists := form[name]; exists {
			return nil, fmt.Errorf("%w: duplicate avatar form field", recorderr.ErrInvalid)
		}
		value, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil || int64(len(value)) > limit {
			return nil, fmt.Errorf("%w: avatar form field exceeds its size limit", recorderr.ErrInvalid)
		}
		form[name] = value
	}
}

func (a *identityRoutes) avatarUpdate(form map[string][]byte) (identitydata.AvatarUpdate, error) {
	var update identitydata.AvatarUpdate
	if value, ok := form["chatThemeColorOverride"]; ok {
		color := strings.ToLower(strings.TrimSpace(string(value)))
		if color != "" && !themeColor.MatchString(color) {
			return update, fmt.Errorf("%w: theme color must be #RRGGBB", recorderr.ErrInvalid)
		}
		update.ChatThemeColorOverride = &color
	}
	for _, name := range []string{"removeImage", "removeDarkmodeImage"} {
		if value, ok := form[name]; ok && string(value) != "true" {
			return update, fmt.Errorf("%w: %s must be true", recorderr.ErrInvalid, name)
		}
	}
	if _, remove := form["removeImage"]; remove {
		if _, light := form["image"]; light {
			return update, fmt.Errorf("%w: choose to upload or remove the main avatar", recorderr.ErrInvalid)
		}
		empty := ""
		update.ActiveStem, update.ImagePath, update.DarkmodeImagePath = &empty, &empty, &empty
		update.WorkingImagePath, update.WorkingDarkmodeImagePath = &empty, &empty
	}
	if _, remove := form["removeDarkmodeImage"]; remove {
		if _, dark := form["darkmodeImage"]; dark {
			return update, fmt.Errorf("%w: choose to upload or remove the dark avatar", recorderr.ErrInvalid)
		}
		empty := ""
		update.DarkmodeImagePath = &empty
	}
	if data, ok := form["image"]; ok {
		img, err := identity.PrepareImage(data)
		if err != nil {
			return update, err
		}
		path, stem, err := a.avatarMedia.SavePreparedImage(img)
		if err != nil {
			return update, err
		}
		update.ActiveStem, update.ImagePath, update.ChatThemeColor = &stem, &path, &img.ThemeColor
	}
	if data, ok := form["darkmodeImage"]; ok {
		path, _, err := a.avatarMedia.SaveImage(bytes.NewReader(data))
		if err != nil {
			return update, err
		}
		update.DarkmodeImagePath = &path
	}
	return update, nil
}

func (a *identityRoutes) avatarImage(w http.ResponseWriter, r *http.Request) {
	appearance := r.URL.Query().Get("appearance")
	if appearance != "" && appearance != "light" && appearance != "dark" {
		writeError(w, 404, "not_found")
		return
	}
	for _, field := range []string{"part", "media"} {
		if kind := r.URL.Query().Get(field); kind != "" && kind != "image" && kind != "still" {
			writeError(w, 404, "not_found")
			return
		}
	}
	avatar, err := a.store.Avatar(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	avatar = identity.ResolveAvatar(avatar)
	path := avatar.ImagePath
	if appearance == "dark" && avatar.DarkmodeImagePath != nil && *avatar.DarkmodeImagePath != "" {
		path = *avatar.DarkmodeImagePath
	}
	a.serveAvatarFile(w, r, path, avatar.Revision)
}

func (a *identityRoutes) serveAvatarFile(w http.ResponseWriter, r *http.Request, path string, revision int64) {
	etag, cache, ok := avatarValidator(w, r, path, revision)
	if !ok {
		return
	}
	if r.URL.Query().Has("size") {
		a.serveAvatarPreview(w, r, path, etag, cache)
		return
	}
	file, mime, err := a.avatarMedia.OpenImage(path)
	if errors.Is(err, os.ErrNotExist) {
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
	w.Header().Set("ETag", etag)
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func (a *identityRoutes) identityEvents(w http.ResponseWriter, r *http.Request) {
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		writeError(w, http.StatusServiceUnavailable, "capacity")
		return
	}
	watch := func() <-chan struct{} {
		if d, ok := a.identity.(interface{ IdentityChanges() <-chan struct{} }); ok {
			return d.IdentityChanges()
		}
		return nil
	}
	document := watch()
	wake := a.watchEvents()
	p, err := a.currentIdentity(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	controller := http.NewResponseController(w)
	write := func(frame string) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		if _, err := io.WriteString(w, frame); err != nil {
			return err
		}
		return controller.Flush()
	}
	publish := func(p identityView) error {
		event, err := json.Marshal(p)
		if err != nil {
			return err
		}
		return write("event: identity.updated\ndata: " + string(event) + "\n\n")
	}
	if publish(p) != nil {
		return
	}
	interval := eventRescan
	if wake == nil {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if write(": keepalive\n\n") != nil {
				return
			}
			continue
		case <-wake:
			settleEvents(r.Context())
		case <-document:
		case <-ticker.C:
		}
		wake = a.watchEvents()
		document = watch()
		current, err := a.currentIdentity(r.Context())
		if err != nil {
			return
		}
		if current.Profile != p.Profile || current.Avatar.Revision != p.Avatar.Revision {
			if publish(current) != nil {
				return
			}
			p = current
		}
	}
}
