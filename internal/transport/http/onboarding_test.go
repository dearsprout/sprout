package http

import (
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"

	"github.com/dearsprout/sprout/internal/features/identity"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type onboardingAPIStore struct {
	stubStore
	action  string
	known   bool
	input   onboardingdata.OnboardingInput
	failure error
}

func (s *onboardingAPIStore) Onboarding(context.Context) (onboardingdata.Onboarding, error) {
	return onboardingdata.Onboarding{SessionID: "primary", Phase: "not_started", Execution: "main_session"}, nil
}
func (s *onboardingAPIStore) ChangeOnboarding(_ context.Context, action string, in onboardingdata.OnboardingInput, model workdata.ModelRequest, known bool) (onboardingdata.Onboarding, error) {
	s.action, s.known, s.input = action, known, in
	if s.failure != nil {
		return onboardingdata.Onboarding{}, s.failure
	}
	if _, err := model.Resolve(); err != nil {
		return onboardingdata.Onboarding{}, err
	}
	return onboardingdata.Onboarding{SessionID: "primary", Phase: "welcome_pending", WorkID: "welcome", Execution: "main_session"}, nil
}
func TestOnboardingHTTPContract(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	store := &onboardingAPIStore{}
	handler := newTestServer(store, Config{Models: []string{"main"}, Identity: docs})
	for _, path := range []string{"/api/v1/onboarding/start", "/api/v1/onboarding/retry"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, onboardingJSONRequest(http.MethodPost, "http://localhost"+path, strings.NewReader(`{"locale":"en","workId":"previous"}`)))
		if res.Code != 200 || store.known || store.input.WorkID != "previous" || !strings.Contains(res.Body.String(), `"execution":"main_session"`) {
			t.Fatalf("%s %d %s", path, res.Code, res.Body)
		}
	}
	name := "Sprout"
	if _, err := docs.Update(identity.Update{Name: &name}); err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, onboardingJSONRequest(http.MethodPost, "http://localhost/api/v1/onboarding/start", strings.NewReader(`{}`)))
	if res.Code != 200 || !store.known {
		t.Fatal(res.Code, store.known)
	}
	store.failure = workdata.ErrModelUnavailable
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, onboardingJSONRequest(http.MethodPost, "http://localhost/api/v1/onboarding/start", strings.NewReader(`{}`)))
	if res.Code != 503 || !strings.Contains(res.Body.String(), "model_unavailable") {
		t.Fatal(res.Code, res.Body)
	}
	store.failure = recorderr.ErrConflict
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, onboardingJSONRequest(http.MethodPost, "http://localhost/api/v1/onboarding/retry", strings.NewReader(`{}`)))
	if res.Code != 409 {
		t.Fatal(res.Code, res.Body)
	}
}

func onboardingJSONRequest(method, path string, body *strings.Reader) *http.Request {
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Content-Type", "application/json")
	return r
}
