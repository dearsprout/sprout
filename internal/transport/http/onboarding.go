package http

import (
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"errors"

	"net/http"
)

type onboardingStore interface {
	Onboarding(context.Context) (onboardingdata.Onboarding, error)
	ChangeOnboarding(context.Context, string, onboardingdata.OnboardingInput, workdata.ModelRequest, bool) (onboardingdata.Onboarding, error)
}

func (a *conversationRoutes) registerOnboarding(mux *http.ServeMux) {
	store, ok := a.store.(onboardingStore)
	if !ok {
		return
	}
	read := func(w http.ResponseWriter, r *http.Request) {
		o, err := store.Onboarding(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, o)
	}
	mux.HandleFunc("GET /api/v1/onboarding", read)
	for _, route := range []struct{ path, action string }{
		{"/api/v1/onboarding/start", "start"},
		{"/api/v1/onboarding/retry", "retry"},
	} {
		mux.HandleFunc("POST "+route.path, func(w http.ResponseWriter, r *http.Request) {
			var in onboardingdata.OnboardingInput
			if !readJSON(w, r, &in) {
				return
			}
			known := false
			if a.identity != nil {
				var err error
				known, err = a.identity.HasSavedName()
				if err != nil {
					a.fail(w, r, err)
					return
				}
			}
			o, err := store.ChangeOnboarding(r.Context(), route.action, in, a.modelRequest(""), known)
			if errors.Is(err, workdata.ErrModelUnavailable) {
				writeError(w, http.StatusServiceUnavailable, "model_unavailable")
				return
			}
			if err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, o)
		})
	}
}
