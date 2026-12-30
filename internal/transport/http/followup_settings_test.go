package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type followupSettingsStore struct {
	followupPort
	current workdata.Settings
}

func (s *followupSettingsStore) Settings(context.Context, string) (workdata.Settings, error) {
	return s.current, nil
}

func (s *followupSettingsStore) SetSettings(_ context.Context, _ string, current workdata.Settings) error {
	s.current = current
	return nil
}

func TestClientSettingsPreserveConversationalGuidance(t *testing.T) {
	store := &followupSettingsStore{current: workdata.Settings{Guidance: "只问漫画"}}
	routes := followupRoutes{store: store}
	const endpoint = "/api/v1/followup?sessionId=main"
	for _, method := range []string{http.MethodPut, http.MethodGet} {
		res := httptest.NewRecorder()
		if method == http.MethodPut {
			req := httptest.NewRequest(method, endpoint, strings.NewReader(`{"followups":true,"quietFrom":"22:00","quietTo":"07:00","timeZone":"UTC"}`))
			req.Header.Set("Content-Type", "application/json")
			routes.setFollowupSettings(res, req)
		} else {
			routes.getFollowupSettings(res, httptest.NewRequest(method, endpoint, nil))
		}
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "guidance") || !strings.Contains(res.Body.String(), `"followups":true`) ||
			store.current.Guidance != "只问漫画" || store.current.QuietFrom != "22:00" || store.current.QuietTo != "07:00" {
			t.Fatal("delivery controls changed or exposed conversational guidance")
		}
	}
}
