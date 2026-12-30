package connector

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestSyncResponsePolicy(t *testing.T) {
	dir := t.TempDir()
	desc := `id: fixture
title: Fixture
description: Fixture calendar
require_auth: true
sync:
  fetch_kind: calendar
  cadence_minutes: 60
  read_methods: [events.list]
`
	if err := os.WriteFile(filepath.Join(dir, "connector.yaml"), []byte(desc), 0600); err != nil {
		t.Fatal(err)
	}
	const manifest = `version: 1
connector: fixture
cli: {binary: fixture}
actions:
  read:
    default: allow
    label: Read
%s    methods:
      events.list:
        label: List
%s      events.get: {label: Detail}
commands: {events.list: events.list}
%s`
	const class = "data_classes:\n  event_details:\n    governed_by: events.get\n    emitted_by: [events.list]\n"
	target := SyncTarget{ConnectorID: "fixture", AccountID: "test-account", Generation: 1,
		Commands: map[string]string{"events.list": "events.list"}}
	const sectionGuard = "    response_guard: verification_codes\n"
	const methodGuard = "        response_guard: verification_codes\n"
	const disabled = "        response_guard: disabled\n"
	var originalPlan string
	for _, test := range []struct {
		name, section, method, classes string
		protected, configured          bool
	}{
		{name: "plain"},
		{name: "inherited guard", section: sectionGuard, protected: true, configured: true},
		{name: "method guard", method: methodGuard, protected: true, configured: true},
		{name: "explicit override", section: sectionGuard, method: disabled},
		{name: "override with data class", section: sectionGuard, method: disabled, classes: class, protected: true},
		{name: "guard with data class", section: sectionGuard, classes: class, protected: true},
		{name: "unknown guard", method: "        response_guard: future_guard\n", protected: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := fmt.Sprintf(manifest, test.section, test.method, test.classes)
			if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(wire), 0600); err != nil {
				t.Fatal(err)
			}
			packages, err := LoadPackages(dir)
			if err != nil {
				t.Fatal(err)
			}
			pkg := packages[0]
			// Any gateway request would panic on the uninitialized transport.
			// A protected read must return before the gateway or driver runs.
			binding := &packageBinding{pkg: pkg, gateway: &remote.Gateway{}, executor: "/fixture"}
			catalog, err := New(Registration{Definition: pkg.Definition, Status: binding.status, binding: binding})
			if err != nil {
				t.Fatal(err)
			}
			job, err := catalog.SyncJob(target)
			if !test.protected {
				if err != nil || job.Plan == "" {
					t.Fatalf("plan=%q, err=%v", job.Plan, err)
				}
				if originalPlan == "" {
					originalPlan = job.Plan
				}
				if job.Plan != originalPlan {
					t.Fatalf("disabled guard changed the existing plan: %s", job.Plan)
				}
			} else {
				if !errors.Is(err, ErrSyncResponsePolicy) || job.Plan != "" {
					t.Fatalf("protected method admitted: plan=%q, err=%v", job.Plan, err)
				}
				_, err = catalog.ReadSyncPage(t.Context(), target, time.Now(), "events.list", "")
				if !errors.Is(err, ErrSyncResponsePolicy) {
					t.Fatalf("protected method bypassed admission: %v", err)
				}
			}
			binding.responseGuard = "/fixture"
			job, err = catalog.SyncJob(target)
			switch {
			case test.configured:
				if err != nil || job.Plan == "" || job.Plan == originalPlan {
					t.Fatalf("guard did not admit a distinct plan: plan=%q, err=%v", job.Plan, err)
				}
			case test.protected:
				if !errors.Is(err, ErrSyncResponsePolicy) || job.Plan != "" {
					t.Fatalf("configured guard widened the policy: plan=%q, err=%v", job.Plan, err)
				}
			default:
				if err != nil || job.Plan != originalPlan {
					t.Fatalf("configuring guard changed an unguarded plan: plan=%q, err=%v", job.Plan, err)
				}
			}
			if test.classes != "" {
				binding.dataClassAdapter = []string{"event_details"}
				job, err = catalog.SyncJob(target)
				if err != nil || job.Plan == "" || job.Plan == originalPlan {
					t.Fatalf("data class did not admit a distinct plan: plan=%q, err=%v", job.Plan, err)
				}
			}
		})
	}
}

func TestSyncGuardsOnlyObservations(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/connectors":
			fmt.Fprint(w, `[{"id":"fixture","state":"connected"}]`)
		case "/api/connectors/fixture/permissions":
			fmt.Fprint(w, `{"sections":[{"groups":[{"methods":[{"key":"events.list","mode":"allow"}]}]}]}`)
		case "/api/connectors/fixture/scopes/events.list/status":
			fmt.Fprint(w, `{"status":"granted","account_id":"test-account","granted_scopes":[]}`)
		default:
			t.Errorf("unexpected gateway request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	transport, err := remote.New(gateway.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	const methodID = "events.list"
	pkg := Package{
		Definition: connectorcontract.Definition{ID: "fixture", Name: "Fixture", ManagementKind: connectorcontract.Auth},
		Executable: "fixture-driver",
		Methods: map[string]ManifestMethod{methodID: {
			Method: connectorcontract.Method{ID: methodID}, Section: "read", Permission: "allow", ResponseGuard: verificationCodeGuard,
		}},
		Commands: map[string]string{methodID: methodID},
		Sync:     &Sync{FetchKind: "calendar", CadenceMinutes: 60, ReadMethods: []string{methodID}},
	}
	binding := &packageBinding{pkg: pkg, gateway: transport, executor: writeSyncExecutable(t, "driver", `
/bin/cat >/dev/null
printf '%s\n' '{"sync":{"cursor":"private-cursor","more":true,"observations":[{"id":"first","evidence":{"title":"raw fixture title"}},{"id":"second","evidence":{"title":"ordinary fixture"}}]},"private":"driver envelope"}'
`)}
	catalog, err := New(Registration{Definition: pkg.Definition, Status: binding.status, binding: binding})
	if err != nil {
		t.Fatal(err)
	}
	target := SyncTarget{
		ConnectorID: "fixture", AccountID: "test-account", Generation: 1,
		Commands: map[string]string{methodID: methodID},
	}
	const first = `{"id":"first","evidence":{"title":"protected fixture title"}}`
	const second = `{"id":"second","evidence":{"title":"ordinary fixture"}}`
	for _, test := range []struct {
		name, result string
		release      bool
	}{
		{"sanitized", "[" + first + "," + second + "]", true},
		{"guard replaced during read", "[" + first + "," + second + "]", false},
		{"count changed", "[" + first + "]", false},
		{"order changed", "[" + second + "," + first + "]", false},
		{"ID changed", `[{"id":"different","evidence":{}},` + second + "]", false},
		{"evidence no longer object", `[{"id":"first","evidence":"protected"},` + second + "]", false},
		{"additional fields", `[{"id":"first","evidence":{},"extra":true},` + second + "]", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding.responseGuard = writeSyncExecutable(t, "guard", `
input=$(/bin/cat)
case "$input" in
  *private-cursor*|*cursor-before*|*driver\ envelope*|*'"sync"'*|*'"more"'*) exit 30 ;;
esac
case "$input" in
  *'"result":[{"id":"first","evidence":{"title":"raw fixture title"}},{"id":"second","evidence":{"title":"ordinary fixture"}}]'*) ;;
  *) exit 31 ;;
esac
printf '%s\n' '{"decision":"release","result":`+test.result+`}'
`)
			if test.name == "guard replaced during read" {
				base := transport.HTTP.Transport
				defer func() { transport.HTTP.Transport = base }()
				checks := 0
				transport.HTTP.Transport = serviceRoundTrip(func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/api/connectors/fixture/permissions" {
						checks++
						if checks == 2 {
							binding.responseGuard = writeSyncExecutable(t, "replacement", `/bin/cat >/dev/null
printf '%s\n' '{"decision":"release","result":`+test.result+`}'
`)
						}
					}
					return base.RoundTrip(r)
				})
			}
			page, err := catalog.ReadSyncPage(t.Context(), target, time.Now(), methodID, "cursor-before")
			if !test.release {
				if !errors.Is(err, connectorcontract.ErrInvocationUnknown) || page.Cursor != "" || page.More || page.Observations != nil || page.Authorization != nil {
					t.Fatalf("invalid release exposed page: %+v, err=%v", page, err)
				}
				return
			}
			if err != nil || page.Authorization == nil || !page.Authorization.Valid() || page.Cursor != "private-cursor" || !page.More || len(page.Observations) != 2 ||
				string(page.Observations[0].Evidence) != `{"title":"protected fixture title"}` {
				t.Fatalf("guarded page=%+v, err=%v", page, err)
			}
		})
	}
}

func TestSyncDataClassPage(t *testing.T) {
	const methodID = "events.list"
	target := SyncTarget{ConnectorID: "fixture", AccountID: "test-account", Generation: 1,
		Commands: map[string]string{methodID: methodID}}
	const desc = `id: fixture
title: Fixture
description: Fixture calendar
require_auth: true
sync:
  fetch_kind: calendar
  cadence_minutes: 60
  read_methods: [events.list]
`
	const manifest = `version: 1
connector: fixture
cli: {binary: fixture}
actions:
  read:
    default: allow
    label: Read
    methods:
      events.list: {label: List}
      events.get: {label: Detail}
commands: {events.list: events.list}
data_classes:
  event_details:
    governed_by: events.get
    emitted_by: [events.list]
`
	pkgDir := t.TempDir()
	for name, body := range map[string]string{"connector.yaml": desc, "manifest.yaml": manifest} {
		if err := os.WriteFile(filepath.Join(pkgDir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const page = `{"sync":{"cursor":"new","more":true,"observations":[{"id":"event","evidence":{"title":"fixture event"}}]}}`
	for _, test := range []struct {
		name, mode, recheckMode, reply string
		excluded, dispatched           bool
		wantErr                        error
	}{
		{"allow", "allow", "allow", page, false, true, nil},
		{"ask", "ask", "ask", `{"applied_data_class_exclusions":["event_details"],"result":` + page + "}", true, true, nil},
		{"deny missing acknowledgement", "deny", "deny", page, true, true, connectorcontract.ErrInvocationUnknown},
		{"revoke while reading", "allow", "deny", page, false, true, connectorcontract.ErrInvocationUnknown},
		{"governor unknown", "", "", page, false, false, connectorcontract.ErrPermissionDenied},
	} {
		t.Run(test.name, func(t *testing.T) {
			var policyReads atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/connectors":
					fmt.Fprint(w, `[{"id":"fixture","state":"connected"}]`)
				case "/api/connectors/fixture/permissions":
					mode := test.mode
					if policyReads.Add(1) > 1 {
						mode = test.recheckMode
					}
					var governor string
					if mode != "" {
						governor = fmt.Sprintf(`,{"key":"events.get","mode":%q}`, mode)
					}
					fmt.Fprintf(w, `{"sections":[{"groups":[{"methods":[{"key":"events.list","mode":"allow"}%s]}]}]}`, governor)
				case "/api/connectors/fixture/scopes/events.list/status", "/api/connectors/fixture/scopes/events.get/status":
					fmt.Fprint(w, `{"status":"granted","account_id":"test-account","granted_scopes":[]}`)
				default:
					t.Errorf("unexpected gateway request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()
			check := `case "$input" in *'"data_class_exclusions"'*) exit 31 ;; esac`
			if test.excluded {
				check = `case "$input" in *'"data_class_exclusions":["event_details"]'*) ;; *) exit 31 ;; esac`
			}
			driver := writeSyncExecutable(t, "driver", `printf '%s' called >"$(/usr/bin/dirname "$0")/called"
input=$(/bin/cat)
`+check+"\n"+`printf '%s\n' '`+test.reply+"'\n")
			catalog, err := LoadCatalog(Settings{
				Directory: pkgDir, Origin: gateway.URL, Executor: driver, DataClassAdapters: `{"fixture":["event_details"]}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := catalog.ReadSyncPage(t.Context(), target, time.Now(), methodID, "old")
			_, statErr := os.Stat(filepath.Join(filepath.Dir(driver), "called"))
			if (statErr == nil) != test.dispatched {
				t.Fatalf("driver dispatch: %v, page=%+v, err=%v", statErr, got, err)
			}
			if test.wantErr != nil {
				if !errors.Is(err, test.wantErr) || got.Cursor != "" || got.More || got.Observations != nil || got.Authorization != nil {
					t.Fatalf("unsafe page=%+v, err=%v; want %v", got, err, test.wantErr)
				}
				return
			}
			if err != nil || got.Authorization == nil || !got.Authorization.Valid() || got.Cursor != "new" || !got.More || len(got.Observations) != 1 || policyReads.Load() < 2 {
				t.Fatalf("settled page=%+v, err=%v, permission reads=%d", got, err, policyReads.Load())
			}
		})
	}
}

func writeSyncExecutable(t *testing.T, name, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
