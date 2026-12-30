package sqlitetest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	agent "github.com/dearsprout/sprout/internal/features/assistant"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	connectorstools "github.com/dearsprout/sprout/internal/features/connectors/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
)

func NewRuntime(store *sqlite.Store, config inference.Config, catalogue *skills.Catalog, documents *identity.Documents, manager browserdata.Browser, connectors connectorstools.Connectors, opts ...toolspkg.Option) *agent.Runtime {
	authorizer := approval.NewDispatcher(store)
	if connectors != nil {
		authorizer.SetBuiltinConnectorCheck(connectors.IsBuiltin)
	}
	return NewRuntimeWithAuthorizer(store, config, catalogue, documents, manager, connectors, authorizer, opts...)
}

func NewRuntimeWithAuthorizer(store *sqlite.Store, config inference.Config, catalogue *skills.Catalog, documents *identity.Documents, manager browserdata.Browser, connectors connectorstools.Connectors, authorizer agent.Authorizer, opts ...toolspkg.Option) *agent.Runtime {
	model := inference.New(config)
	inbox, receipts := sqlite.RunInbox{Store: store}, sqlite.Receipts{Store: store}
	registry := toolspkg.New(store, catalogue, nil, documents, manager, connectors, opts...)
	store.SetScheduledReadPlan(registry.ApprovalFor)
	return agent.New(roles.Entry(builtin.NewRunner(builtin.Deps{Log: store, LLM: model, Inbox: inbox, Tools: rttool.NewExecutor(rttool.NewRegistry(), receipts)})), store, roles.Blueprints(), roles.Key, store, catalogue, documents, registry, authorizer)
}

func BundledSkillsDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve test source")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "extensions", "skills")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("module root not found")
		}
		dir = parent
	}
}

func Turn(data json.RawMessage) runagent.Checkpoint {
	var cp RunFixture
	if err := json.Unmarshal(data, &cp); err != nil {
		panic(err)
	}
	if cp.ToolInFlight != "" && len(cp.Pending) == 0 {
		cp.Pending = []rttool.Call{{ToolCall: llm.ToolCall{ID: cp.ToolInFlight, Name: "test.admission", Arguments: "{}"}, Step: 1}}
	}
	return cp.view().Cursor
}

func CommitFixture(s *sqlite.Store, ctx context.Context, work workdata.Work, data json.RawMessage) error {
	if work.KindPolicy().Observation {
		return s.SaveObservation(ctx, work, data)
	}
	var cp RunFixture
	if err := json.Unmarshal(data, &cp); err != nil {
		return err
	}
	var extra struct {
		Activity      string
		ModelInFlight bool
	}
	if e := json.Unmarshal(data, &extra); e != nil {
		return e
	}
	cp.Active = cp.Active || extra.ModelInFlight
	if n := map[string]string{"setting_goal": "goal.create", "creating_file": "artifact.write", "browsing_web": "browser.act"}[extra.Activity]; n != "" {
		cp.Pending = []rttool.Call{{ToolCall: llm.ToolCall{Name: n, ID: "activity", Arguments: "{}"}, Step: 1}}
	}
	return RecordTrace(s, ctx, work, cp)
}
