package http

import (
	registry "github.com/dearsprout/sprout/internal/registry"

	resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"fmt"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const skillListPath = "/api/v1/skills"
const testSkillID = "local-report"

type testSkillView struct {
	ID                   string `json:"id"`
	Version              string `json:"version"`
	Installed            bool   `json:"installed"`
	Enabled              bool   `json:"enabled"`
	Editable             bool   `json:"editable"`
	Available            bool   `json:"available"`
	Reason               string `json:"reason"`
	Scope                string `json:"scope"`
	Revision             int64  `json:"revision"`
	RequiredCapabilities []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Status      string `json:"status"`
		Scope       string `json:"scope"`
	} `json:"requiredCapabilities"`
}

type testSkillPolicyStore map[string]skills.Policy

func (s testSkillPolicyStore) SkillPolicies(context.Context) (map[string]skills.Policy, error) {
	return maps.Clone(s), nil
}

func (s testSkillPolicyStore) SkillPolicy(_ context.Context, id string) (skills.Policy, error) {
	if policy, ok := s[id]; ok {
		return policy, nil
	}
	return skills.Policy{Enabled: true}, nil
}

func (s testSkillPolicyStore) SaveSkillPolicy(_ context.Context, id string, policy skills.Policy, revision int64) (skills.Policy, error) {
	if s[id].Revision != revision {
		return skills.Policy{}, recorderr.ErrConflict
	}
	policy.Revision = revision + 1
	s[id] = policy
	return policy, nil
}

func testSkillAPI(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	skillDir := filepath.Join(dir, testSkillID)
	if err := os.Mkdir(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const input = "---\nname: Local report\ndescription: A report guide\nrequires: [local_resources]\n---\nprivate-test-skill-body\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := registry.ManagedSkills(resources.Reader{}, "../../../extensions/skills", dir)
	if err != nil {
		t.Fatal(err)
	}
	return newTestServer(&stubStore{}, Config{Skills: skills.NewCatalog(items, testSkillPolicyStore{})})
}

func requestSkill(t *testing.T, api http.Handler, method, path, body, origin string, status int) []byte {
	t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	return w.Body.Bytes()
}

func decodeSkillResponse[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode skill response: %v", err)
	}
	return value
}

func listedSkill(t *testing.T, api http.Handler, id string) testSkillView {
	t.Helper()
	data := requestSkill(t, api, http.MethodGet, skillListPath, "", "", http.StatusOK)
	if strings.Contains(string(data), "private-test-skill-body") {
		t.Fatal("skill list exposed instruction content")
	}
	for _, view := range decodeSkillResponse[[]testSkillView](t, data) {
		if view.ID == id {
			return view
		}
	}
	t.Fatalf("skill %q missing from directory", id)
	return testSkillView{}
}

func TestSkillEnablementAndGrantHTTP(t *testing.T) {
	api := testSkillAPI(t)
	plain := listedSkill(t, api, "sprout-planning")
	if !plain.Installed || !plain.Enabled || !plain.Available ||
		plain.RequiredCapabilities == nil || len(plain.RequiredCapabilities) != 0 {
		t.Fatalf("plain skill: %+v", plain)
	}
	local := listedSkill(t, api, testSkillID)
	if !local.Installed || !local.Enabled || !local.Editable || local.Available ||
		local.Version == "" || local.Revision != 0 || local.Scope != "instance" || local.Reason != "missing_grants" {
		t.Fatalf("initial policy: %+v", local)
	}
	if len(local.RequiredCapabilities) != 1 {
		t.Fatalf("required capabilities: %+v", local.RequiredCapabilities)
	}
	permission := local.RequiredCapabilities[0]
	if permission.ID != "local_resources" || permission.Status != "missing" || permission.Scope != "instance" ||
		permission.Name == "" || permission.Description == "" {
		t.Fatalf("required permission: %+v", permission)
	}

	path := skillListPath + "/" + testSkillID
	grant := func(granted bool, version string, revision int64, status int) []byte {
		return requestSkill(t, api, http.MethodPut, path+"/grants/local_resources",
			fmt.Sprintf(`{"granted":%t,"version":%q,"revision":%d}`, granted, version, revision), "", status)
	}
	enable := func(enabled bool, revision int64, status int) []byte {
		return requestSkill(t, api, http.MethodPatch, path+"/enablement",
			fmt.Sprintf(`{"enabled":%t,"revision":%d}`, enabled, revision), "", status)
	}
	allowed := decodeSkillResponse[testSkillView](t, grant(true, local.Version, local.Revision, http.StatusOK))
	checkSkillPolicy(t, allowed, true, true, "granted", "")
	if allowed.Version != local.Version || allowed.Revision <= local.Revision {
		t.Fatalf("grant response has unexpected version or revision: %+v", allowed)
	}
	grant(false, "stale-version", allowed.Revision, http.StatusConflict)
	grant(false, local.Version, local.Revision, http.StatusConflict)
	enable(false, local.Revision, http.StatusConflict)

	disabled := decodeSkillResponse[testSkillView](t, enable(false, allowed.Revision, http.StatusOK))
	checkSkillPolicy(t, disabled, false, false, "granted", "disabled")
	revoked := decodeSkillResponse[testSkillView](t, grant(false, local.Version, disabled.Revision, http.StatusOK))
	checkSkillPolicy(t, revoked, false, false, "missing", "disabled")
	enabled := decodeSkillResponse[testSkillView](t, enable(true, revoked.Revision, http.StatusOK))
	checkSkillPolicy(t, enabled, true, false, "missing", "missing_grants")

	unknownBody := fmt.Sprintf(`{"granted":true,"version":%q,"revision":%d}`, local.Version, enabled.Revision)
	requestSkill(t, api, http.MethodPut, path+"/grants/unknown", unknownBody, "", http.StatusNotFound)
	unneededBody := fmt.Sprintf(`{"granted":true,"version":%q,"revision":%d}`, plain.Version, plain.Revision)
	requestSkill(t, api, http.MethodPut, skillListPath+"/planning/grants/local_resources", unneededBody, "", http.StatusNotFound)
	readBack := listedSkill(t, api, testSkillID)
	checkSkillPolicy(t, readBack, true, false, "missing", "missing_grants")
	if readBack.Revision != enabled.Revision {
		t.Fatalf("read-back revision = %d, want %d", readBack.Revision, enabled.Revision)
	}
}

func checkSkillPolicy(t *testing.T, view testSkillView, enabled, available bool, grant, reason string) {
	t.Helper()
	if view.ID != testSkillID || view.Enabled != enabled || view.Available != available || view.Reason != reason ||
		len(view.RequiredCapabilities) != 1 || view.RequiredCapabilities[0].Status != grant {
		t.Fatalf("unexpected policy: %+v", view)
	}
}

func TestSkillPolicyRejectsCrossOriginWrites(t *testing.T) {
	api := testSkillAPI(t)
	before := listedSkill(t, api, testSkillID)
	path := skillListPath + "/" + testSkillID
	const foreignOrigin = "http://localhost:8080"
	requestSkill(t, api, http.MethodPatch, path+"/enablement",
		`{"enabled":false,"revision":0}`, foreignOrigin, http.StatusForbidden)
	requestSkill(t, api, http.MethodPut, path+"/grants/local_resources",
		fmt.Sprintf(`{"granted":true,"version":%q,"revision":0}`, before.Version), foreignOrigin, http.StatusForbidden)
	after := listedSkill(t, api, testSkillID)
	checkSkillPolicy(t, after, true, false, "missing", "missing_grants")
	if after.Revision != before.Revision {
		t.Fatalf("cross-origin writes changed skill revision from %d to %d", before.Revision, after.Revision)
	}
}
