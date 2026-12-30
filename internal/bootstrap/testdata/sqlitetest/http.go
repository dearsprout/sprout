package sqlitetest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func PCRequest(t *testing.T, api http.Handler, method, path, body string, want int) []byte {
	t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

func ReadingRequest(ctx context.Context, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func SettingsRequest(t *testing.T, handler http.Handler, method, path, body string, status int) string {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "http://localhost"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

func NewSecurityHTTP(store *sqlite.Store, cfg server.Config) http.Handler {
	m := approval.NewManagement(store, store, store, store)
	cfg.Permissions = m
	cfg.BrowserGrants = m
	cfg.DynamicPermissions = m
	return server.New(store, cfg)
}

func PrioritizeApprovalWork(ctx context.Context, s *sqlite.Store, id string) error {
	_, err := s.Pool.ExecContext(ctx, `UPDATE work_items SET priority=10000 WHERE work_id=?1`, id)
	return err
}

func Authorize(ctx context.Context, s *sqlite.Store, work workdata.Work, action permissions.Action) (permissions.Result, error) {
	outcome, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, action, Turn(json.RawMessage(`{"version":1,"toolInFlight":"fixture"}`)))
	return outcome.Result, err
}
