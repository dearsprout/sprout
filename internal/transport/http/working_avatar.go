package http

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"fmt"

	"github.com/dearsprout/sprout/internal/features/identity"
	"net/http"
	"net/url"
)

type avatarVariantsView struct {
	Working workingAvatarView `json:"working"`
}

type workingAvatarView struct {
	Image         string `json:"image,omitempty"`
	DarkmodeImage string `json:"darkmodeImage,omitempty"`
	Revision      int64  `json:"revision"`
}

func workingAvatarVariant(avatar identitydata.AvatarState) *avatarVariantsView {
	avatar = identity.ResolveAvatar(avatar)
	if avatar.WorkingImagePath == nil && avatar.WorkingDarkmodeImagePath == nil {
		return nil
	}
	working := workingAvatarView{Revision: avatar.Revision}
	if avatar.WorkingImagePath != nil {
		working.Image = avatarURL("working/image", *avatar.WorkingImagePath, avatar.Revision, url.Values{"appearance": {"light"}})
	}
	if avatar.WorkingDarkmodeImagePath != nil {
		working.DarkmodeImage = avatarURL("working/image", *avatar.WorkingDarkmodeImagePath, avatar.Revision, url.Values{"appearance": {"dark"}})
	}
	return &avatarVariantsView{Working: working}
}

func (a *identityRoutes) registerWorkingAvatar(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v1/assistant/avatar/working", a.updateWorkingAvatar)
	mux.HandleFunc("GET /api/v1/assistant/avatar/working/image", a.workingAvatarImage)
}

func (a *identityRoutes) updateWorkingAvatar(w http.ResponseWriter, r *http.Request) {
	form, err := readAvatarForm(w, r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if _, theme := form["chatThemeColorOverride"]; theme || len(form) == 0 {
		writeError(w, http.StatusBadRequest, "expected a working avatar image or removal")
		return
	}
	light, err := prepareWorkingImage(form, "image", "removeImage")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	dark, err := prepareWorkingImage(form, "darkmodeImage", "removeDarkmodeImage")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	lightPath, err := a.saveWorkingImage(light)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	darkPath, err := a.saveWorkingImage(dark)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	avatar, err := a.store.UpdateAvatar(r.Context(), identitydata.AvatarUpdate{
		WorkingImagePath: lightPath, WorkingDarkmodeImagePath: darkPath,
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p, err := a.identity.Read()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, presentIdentity(p, avatar))
}

type workingImageChange struct {
	remove bool
	image  *identity.PreparedImage
}

func prepareWorkingImage(form map[string][]byte, field, removeField string) (workingImageChange, error) {
	data, supplied := form[field]
	if remove, exists := form[removeField]; exists {
		if supplied || string(remove) != "true" {
			return workingImageChange{}, fmt.Errorf("%w: %s conflicts with %s or is not true", recorderr.ErrInvalid, removeField, field)
		}
		return workingImageChange{remove: true}, nil
	}
	if !supplied {
		return workingImageChange{}, nil
	}
	image, err := identity.PrepareImage(data)
	if err != nil {
		return workingImageChange{}, err
	}
	return workingImageChange{image: &image}, nil
}

func (a *identityRoutes) saveWorkingImage(change workingImageChange) (*string, error) {
	if change.remove {
		empty := ""
		return &empty, nil
	}
	if change.image == nil {
		return nil, nil
	}
	path, _, err := a.avatarMedia.SavePreparedImage(*change.image)
	return &path, err
}

func (a *identityRoutes) workingAvatarImage(w http.ResponseWriter, r *http.Request) {
	theme := r.URL.Query().Get("appearance")
	if theme != "" && theme != "light" && theme != "dark" {
		writeError(w, 404, "not_found")
		return
	}
	avatar, err := a.store.Avatar(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	avatar = identity.ResolveAvatar(avatar)
	path := avatar.WorkingImagePath
	if theme == "dark" {
		path = avatar.WorkingDarkmodeImagePath
	}
	if path == nil {
		writeError(w, 404, "not_found")
		return
	}
	a.serveAvatarFile(w, r, *path, avatar.Revision)
}
