package tools

import (
	"context"
	"encoding/json"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestRegistrationIndependentPublishedSchemaAndRoleScopes(t *testing.T) {
	body, e := os.ReadFile("../../features/process/tools/schemas/process.json")
	if e != nil {
		t.Fatal(e)
	}
	var specs []struct {
		Name       string
		Parameters map[string]any
	}
	if e = json.Unmarshal(body, &specs); e != nil {
		t.Fatal(e)
	}
	r := New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(context.Context, workdata.Work, rttool.Call) (string, error) { return `{}`, nil })))
	for _, kind := range []string{"chat", "subagent", "research", "feed", "ideas", "goal", "unknown"} {
		w := workdata.Work{Submission: workdata.Submission{Kind: kind}}
		loaded := r.DeferredSpecs(t.Context(), w, []string{"process"})
		count := 0
		for _, got := range loaded {
			if !strings.HasPrefix(got.Name, "process.") {
				continue
			}
			count++
			for _, want := range specs {
				if got.Name != want.Name {
					continue
				}
				raw, _ := json.Marshal(got.Parameters)
				var parameters map[string]any
				json.Unmarshal(raw, &parameters)
				delete(parameters, "additionalProperties")
				if !reflect.DeepEqual(parameters, want.Parameters) {
					t.Fatal("published schema changed", got.Name)
				}
				if strings.TrimSpace(got.Description) == "" {
					t.Fatal("missing prompt")
				}
			}
		}
		wantCount := 0
		if kind == "chat" {
			wantCount = 8
		}
		if count != wantCount {
			t.Fatal(kind, count)
		}
	}
	for _, data := range []string{"", "  \n\t", "中文\n", "\x00"} {
		raw, _ := json.Marshal(map[string]any{"session_id": "p", "data": data})
		called := false
		r = New(nil, nil, nil, nil, nil, nil, WithProcessControls(processControlFunc(func(_ context.Context, _ workdata.Work, c rttool.Call) (string, error) {
			called = true
			if c.Arguments != string(raw) {
				t.Fatal("literal call altered")
			}
			return `{}`, nil
		})))
		got := r.ExecuteAuthorized(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, rttool.Call{ToolCall: llm.ToolCall{Arguments: string(raw), ID: "c", Name: "process.write"}}, permissions.Action{})
		if !called || got.Outcome != toolresult.ToolCompleted {
			t.Fatal(data, got)
		}
	}
}
