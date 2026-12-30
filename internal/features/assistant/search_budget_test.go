package assistant

import (
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"errors"

	"testing"
	"time"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestChatSearchCancellationReachesInjectedRetriever(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "independent search budget", true: "parent cancellation"}[cancelled], func(t *testing.T) {
			invoked := false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			search := webcap.SearchFunc(func(ctx context.Context, q webcap.Query) (webcap.Response, error) {
				invoked = true
				deadline, ok := ctx.Deadline()
				if remaining := time.Until(deadline); !ok || remaining < 29*time.Second || remaining > 30*time.Second {
					t.Fatalf("independent search deadline: %v", remaining)
				}
				if cancelled {
					cancel()
					<-ctx.Done()
					return webcap.Response{}, ctx.Err()
				}
				return webcap.Response{Provider: "fixture", Query: q.Query, Results: []webcap.Result{}}, nil
			})
			store := &workStore{}
			// Deliberately no inference model: retrieval must not require one.
			r := fixtureRuntime(store, nil, nil, nil, toolspkg.New(store, nil, search, nil, nil, nil), testAuthorizer(store))
			r.SetSearcher(search)
			call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"primary_query":{"query":"public release notes","language_code":"en"}}`, ID: "search", Name: "browser.search"}, Step: 1}
			cp := runFixture{Version: 1, System: "test", Rounds: 1, Pending: []rttool.Call{call}, Messages: []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)}}
			err := r.executeTool(ctx, workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", Kind: "chat", Model: "auto"}}, &cp)
			if !invoked {
				t.Fatal("search never dispatched")
			}
			if cancelled {
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
