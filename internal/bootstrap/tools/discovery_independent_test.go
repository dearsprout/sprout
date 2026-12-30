package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type packageIndependentAlarmStore struct {
	Store
	calls []string
}

func (s *packageIndependentAlarmStore) CreateIOSAlarm(context.Context, workdata.Work, string, string, alarmsdata.Schedule) (alarmsdata.Alarm, error) {
	panic("unrequested effect")
}

func (s *packageIndependentAlarmStore) CancelIOSAlarm(context.Context, workdata.Work, string, string, string) (alarmsdata.Alarm, error) {
	panic("unrequested effect")
}

func (s *packageIndependentAlarmStore) AlarmWakeTarget(context.Context, string) ([]byte, error) {
	panic("unrequested wake")
}

func (s *packageIndependentAlarmStore) AlarmTarget(_ context.Context, w workdata.Work) (alarmsdata.Installation, error) {
	id := w.InstallationID
	if id == "" {
		id = "recent"
	}
	return alarmsdata.Installation{ID: id}, nil
}

func (s *packageIndependentAlarmStore) IOSAlarms(_ context.Context, installation string) ([]alarmsdata.Alarm, error) {
	s.calls = append(s.calls, installation)
	return []alarmsdata.Alarm{}, nil
}

func TestDiscoveryAvailabilityAndInstallation(t *testing.T) {
	store := &packageIndependentAlarmStore{}
	r := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "session-a", DeviceBinding: workdata.DeviceBinding{InstallationID: "device-a"}}, SessionKind: "chat"}
	names := func(w workdata.Work) []string {
		out := []string{}
		for _, spec := range r.DeferredSpecs(t.Context(), w, []string{"alarm", "artifact", "cron", "wallet"}) {
			out = append(out, spec.Name)
		}
		return out
	}
	if !slices.Contains(names(work), "alarm.list") {
		t.Fatal("installed device unavailable")
	}
	result := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, Name: "alarm.list"}}, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted || !slices.Equal(store.calls, []string{"device-a"}) {
		t.Fatalf("device-a isolation: %+v %v", result, store.calls)
	}
	work.SessionID = "session-b"
	work.InstallationID = "device-b"
	result = r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, Name: "alarm.list"}}, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted || !slices.Equal(store.calls, []string{"device-a", "device-b"}) {
		t.Fatalf("device-b isolation: %+v %v", result, store.calls)
	}
	work.InstallationID = ""
	if !slices.Contains(names(work), "alarm.list") {
		t.Fatal("web alarm unavailable")
	}
	result = r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, Name: "alarm.list"}}, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted || !slices.Equal(store.calls, []string{"device-a", "device-b", "recent"}) {
		t.Fatal("web did not select recent installation")
	}
	for _, role := range []string{workdata.DelegationBrowser, workdata.DelegationPublicResearch} {
		work.Kind = "subagent"
		work.DelegationRole = role
		work.InstallationID = "device-a"
		for _, name := range names(work) {
			if name == "alarm.list" || name == "cron.create" || name == discovery.LoadToolNamespace {
				t.Fatalf("role %s leaked %s", role, name)
			}
		}
	}
	work.Kind = "chat"
	work.DelegationRole = ""
	work.OnboardingPhase = "welcome"
	if len(names(work)) != 0 || len(r.Namespaces(t.Context(), work)) != 0 {
		t.Fatal("onboarding leaks schemas")
	}
}

func TestDiscoveryRegistryInventoryBoundary(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	if initial := r.DeferredSpecs(t.Context(), work, nil); len(initial) != 5 || !r.initialOnly(initial) {
		t.Fatalf("unexpected initial schemas: %+v", initial)
	}
	for _, namespace := range r.Namespaces(t.Context(), work) {
		if slices.Contains([]string{"wallet", "payments", "mail", "peers", "company_conversation"}, namespace.Name) {
			t.Fatalf("unsupported namespace registered: %+v", namespace)
		}
		if !slices.IsSorted(namespace.Tools) {
			t.Fatalf("nondeterministic inventory: %+v", namespace)
		}
		for _, name := range namespace.Tools {
			if _, found := r.Entries.Lookup(name); !found {
				t.Fatalf("phantom tool %s", name)
			}
		}
	}
	all := r.DeferredSpecs(t.Context(), work, []string{"artifact"})
	for _, spec := range all {
		if spec.Name == artifactsdata.GenerateArtifactImage || spec.Name == artifactsdata.GenerateArtifactVideo {
			t.Fatalf("missing provider disclosed: %s", spec.Name)
		}
	}
	if text := r.NamespaceGuidance(t.Context(), work); strings.Contains(text, `"parameters"`) {
		t.Fatal("full schemas disclosed before load")
	}
}

func TestDiscoveryLoaderWireAndValidation(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	result := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["cron","artifact","cron"]}`, Name: discovery.LoadToolNamespace}}, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted {
		t.Fatal(result)
	}
	header, body, found := strings.Cut(result.Content, "\n")
	if !found {
		t.Fatal("missing plain-text schema receipt")
	}
	var rows []struct {
		Type string
		Tool struct {
			Namespace, Description string
			Functions              []llm.Tool
		}
	}
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Type != "tool" || rows[0].Tool.Namespace != "cron" || rows[1].Tool.Namespace != "artifact" {
		t.Fatalf("bad envelope: %s", body)
	}
	specs := map[string]llm.Tool{}
	for _, spec := range r.Specs(t.Context(), work) {
		specs[spec.Name] = spec
	}
	total := 0
	for _, row := range rows {
		for _, spec := range row.Tool.Functions {
			total++
			gotJSON, _ := json.Marshal(spec)
			expectedJSON, _ := json.Marshal(specs[spec.Name])
			if string(gotJSON) != string(expectedJSON) {
				t.Errorf("schema changed: %s", spec.Name)
			}
		}
	}
	if header != fmt.Sprintf("Loaded 2 namespace(s) with %d function(s). Full schemas:", total) {
		t.Errorf("header=%s", header)
	}
	if !slices.Equal(discovery.LoadedToolNamespaces(result.Content), []string{"cron", "artifact"}) {
		t.Fatal("receipt namespaces not readable")
	}
	for _, args := range []string{`{}`, `{"paths":"cron"}`, `{"paths":[1]}`, `{"paths":null}`, `{"paths":[]}`, `{"paths":[""]}`, `{"paths":["cron"],"extra":true}`, `{"paths":["wallet"]}`, `{"paths":["cron","missing"]}`, `{"paths":["../cron"]}`} {
		got := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, Name: discovery.LoadToolNamespace}}, permissions.Action{})
		if got.Outcome == toolresult.ToolCompleted || len(discovery.LoadedToolNamespaces(got.Content)) != 0 {
			t.Errorf("invalid args accepted: %s => %+v", args, got)
		}
	}
}
