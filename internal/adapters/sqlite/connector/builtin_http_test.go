package connector_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type zhihuTransport func(*http.Request) (*http.Response, error)

func (f zhihuTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBuiltinsHTTP(t *testing.T) {
	s, ctx := sqltest.Database(t)
	home := t.TempDir()
	catalog, err := connector.New()
	sqltest.Require(t, err)
	status := 401
	const secret = "only-test-credential"
	transport := zhihuTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://developer.zhihu.com/api/v1/quota" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Request-Timestamp") == "" {
			t.Fatal("unexpected provider request")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"Code":0,"Data":[]}`))}, nil
	})
	catalog, err = catalog.WithBuiltins(s, home, transport, nil, nil)
	sqltest.Require(t, err)
	h := server.New(s, server.Config{Connectors: catalog, Models: []string{"fixture"}})
	const root = "/api/v1/ios/installations/A0B1C2D3-E4F5-4678-9012-ABCDEF123456"
	const cap = root + "/capabilities"
	const rows = "/api/v1/connectors"
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	request := func(method, path, body string, code int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if code != 401 {
			r.Header.Set("X-Sprout-Installation-Token", token)
		}
		if code == 403 {
			r.Header.Set("Origin", "http://localhost")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), token) {
			t.Fatal("credential leaked")
		}
		if w.Code != code {
			t.Fatalf("%s %s got %d want %d: %.200s", method, path, w.Code, code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	var list []cc.Entry
	registry := tools.New(s, nil, nil, nil, nil, catalog)
	s.SetResearchDefinitions(catalog.ResearchDefinitions)
	work := workdata.Work{Submission: workdata.Submission{Kind: workdata.KindChat}, PrimarySession: true, SessionKind: chat.SessionChat}
	invoke := func(name, args string) string {
		return sqltest.Invoke(registry, ctx, work, tool.Call{ToolCall: llm.ToolCall{Name: name, Arguments: args}})
	}
	checkDiscovery := func(registered bool) {
		t.Helper()
		sqltest.Require(t, json.Unmarshal([]byte(request("GET", rows, "", 200)), &list))
		inventory, err := catalog.MethodPermissionInventory(ctx)
		sqltest.Require(t, err)
		var definitions []cc.ResearchDefinition
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			definitions, err = common.TransactionDefinitions(ctx, tx)
			return err
		}))
		if slices.ContainsFunc(registry.Specs(ctx, work), func(s llm.Tool) bool { return s.Name == "permission.preapprove" }) != registered {
			t.Fatalf("device preapproval visibility, registered=%t", registered)
		}
		guide := registry.Entries.Get("connector.invoke").Guidance(ctx, work)
		for _, id := range []string{"apple_calendar", "apple_maps", "apple_reminders", "ctrip", "kuaidi100", "mail", "netease_music", "weread", "zhihu"} {
			want := registered || !strings.HasPrefix(id, "apple_")
			search := invoke("connector.search", `{"query":"`+id+`"}`)
			if slices.ContainsFunc(list, func(e cc.Entry) bool { return e.ID == id }) != want ||
				slices.ContainsFunc(definitions, func(d cc.ResearchDefinition) bool { return d.ID == id }) != want ||
				slices.ContainsFunc(inventory.Owners, func(o cc.MethodPermissionOwner) bool { return o.ID == id }) != want ||
				strings.Contains(guide, "connector_id="+id) != want || strings.Contains(search, `"id":"`+id+`"`) != want {
				t.Fatalf("registered=%t, expected %s visible=%t, search=%s, guide=%s", registered, id, want, search, guide)
			}
		}
	}
	checkDiscovery(false)
	request("GET", rows+"/apple_calendar", "", 404)
	for _, name := range []string{"connector.connect", "connector.list_commands", "connector.list_accounts"} {
		if result := invoke(name, `{"connector_id":"apple_calendar"}`); !strings.Contains(result, "没有连接 iPhone") {
			t.Fatalf("%s: %s", name, result)
		}
	}
	request("PUT", root, `{"alarmKitAuthorization":"denied"}`, 200)
	checkDiscovery(true)
	for _, e := range list {
		if !e.Available || e.State != "disconnected" || e.Connection.Type == "oauth" {
			t.Fatal(e)
		}
		var policy cc.MethodPermissionSnapshot
		sqltest.Require(t, json.Unmarshal([]byte(request("GET", rows+"/"+e.ID+"/permissions", "", 200)), &policy))
		if len(policy.Sections) == 0 || len(policy.Sections) > 2 {
			t.Fatalf("%s: unexpected section count", e.ID)
		}
		var keys []string
		for i, section := range policy.Sections {
			if section.Label != []string{"读取权限", "写入权限"}[i] || len(section.Groups) != 1 || len(section.Groups[0].Methods) == 0 {
				t.Fatalf("%s: unexpected permission section: %+v", e.ID, section)
			}
			for _, row := range section.Groups[0].Methods {
				if strings.HasSuffix(row.Key, ".read") != (i == 0) || row.ModeSource != "default" ||
					!slices.Equal(row.ModeOptions, []string{"allow", "ask", "deny"}) {
					t.Fatalf("%s: unexpected permission: %+v", e.ID, row)
				}
				keys = append(keys, row.Key)
			}
		}
		if len(keys) != len(e.Methods) {
			t.Fatalf("%s: missing or extra permissions: %v", e.ID, keys)
		}
		for i, method := range e.Methods {
			if keys[i] != method.ID {
				t.Fatalf("%s: unexpected permission order: %v", e.ID, keys)
			}
		}
	}
	for _, p := range []string{cap, root + "/device-requests"} {
		request("GET", p, "", 401)
		request("GET", p, "", 403)
		if request("GET", p, "", 200) != "[]" {
			t.Fatal("expected empty list")
		}
	}
	request("PUT", cap+"/maps", `{"authorization":"denied","enabled":true}`, 200)
	if !strings.Contains(request("GET", rows+"/apple_maps", "", 200), `"state":"connected"`) {
		t.Fatal("maps requires position")
	}
	snap := `{"generatedAt":"2026-12-21T01:00:00Z","rangeStart":"2026-12-14","rangeEnd":"2027-02-19","calendars":[],"events":[]}`
	path := cap + "/calendar/snapshot"
	request("PUT", path, snap, 409)
	request("PUT", cap+"/calendar", `{"authorization":"authorized","enabled":true}`, 200)
	first := request("PUT", path, snap, 200)
	if older := request("PUT", path, strings.Replace(snap, "21T", "20T", 1), 200); older != first {
		t.Fatal("stale snapshot accepted")
	}
	request("PUT", path, strings.Replace(snap, "21T", "22T", 1), 200)
	raw, _, err := s.DeviceSnapshot(ctx, strings.ToLower(strings.TrimPrefix(root, "/api/v1/ios/installations/")), "calendar")
	if err != nil || !strings.Contains(string(raw), "22T") {
		t.Fatal("snapshot not replaced", err)
	}
	if !strings.Contains(request("GET", rows+"/apple_calendar", "", 200), "lastSyncedAt") {
		t.Fatal("sync time missing")
	}
	request("PUT", path, strings.Repeat(" ", 2<<20)+snap, 413)
	request("PUT", root+"/device-requests/expired/result", `{"status":"failed"}`, 409)
	request("PUT", root+"/device-requests/expired/result", strings.Repeat(" ", 512<<10)+"{}", 413)
	request("POST", rows+"/apple_calendar/disconnect", "{}", 200)
	request("PUT", path, snap, 409)
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM ios_capabilities WHERE capability_id='calendar' AND (is_enabled OR snapshot_json IS NOT NULL)").Scan(&count))
	if count != 0 {
		t.Fatal("calendar not removed")
	}
	var tree cc.MethodPermissionSnapshot
	permissions := rows + "/apple_calendar/permissions"
	sqltest.Require(t, json.Unmarshal([]byte(request("GET", permissions, "", 200)), &tree))
	if mode, _ := tree.MethodMode("calendar.manage"); mode != "ask" {
		t.Fatal(mode)
	}
	patch := `{"methodId":"calendar.manage","mode":"deny","revision":"` + tree.Revision + `"}`
	sqltest.Require(t, json.Unmarshal([]byte(request("PATCH", permissions, patch, 200)), &tree))
	request("PATCH", permissions, patch, 409)
	if mode, _ := tree.MethodMode("calendar.manage"); mode != "deny" {
		t.Fatal(mode)
	}
	request("DELETE", permissions, `{"revision":"`+tree.Revision+`"}`, 200)
	put := func(code int) string {
		return request("PUT", rows+"/zhihu/credential", `{"fields":{"code":"`+secret+`"}}`, code)
	}
	request("PUT", rows+"/zhihu/credential", `{"credential":"old"}`, 400)
	request("PUT", rows+"/mail/credential", `{"variant":"custom","fields":{"email":"me@example.net","code":"abc"}}`, 422)
	if body := request("GET", rows+"/mail", "", 200); !strings.Contains(body, `"variants":[`) || strings.Contains(body, `"type":"credential","label"`) {
		t.Fatal("wrong mail form")
	}
	request("POST", rows+"/netease_music/sign-in", "{}", 422)
	if body := request("GET", rows+"/netease_music/sign-in/missing", "", 200); body != `{"state":"expired"}` {
		t.Fatal(body)
	}
	file := filepath.Join(home, "private", "zhihu.json")
	if !strings.Contains(put(422), "credential_rejected") {
		t.Fatal("rejection missing")
	}
	status = 503
	if !strings.Contains(put(503), "provider_unreachable") {
		t.Fatal("error missing")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("failed credential saved")
	}
	status = 200
	if !strings.Contains(put(200), `"state":"connected"`) {
		t.Fatal("not connected")
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe file")
	}
	request("POST", rows+"/zhihu/disconnect", "{}", 200)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("secret still exists")
	}
}
