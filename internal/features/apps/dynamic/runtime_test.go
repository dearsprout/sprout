package dynamic

import (
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"

	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

const counterProgram = `
return {
  queries: {
    total: ({ state }) => ({ count: state.count }),
    isolation: () => ({
      os: typeof os, process: typeof process, fetch: typeof fetch, require: typeof require,
    }),
  },
  actions: {
    add: ({ state, actionCallId }, { amount }) => ({
      data: { id: actionCallId, count: state.count + amount },
      state: { count: state.count + amount },
      invalidatedQueries: ["total", "total"],
    }),
  },
};
`

func TestDynamicWorkerExecutesQueriesAndActions(t *testing.T) {
	ctx := context.Background()
	definition, err := Inspect(ctx, counterProgram)
	if err != nil {
		t.Fatal(err)
	}
	initial := json.RawMessage(`{"count":2}`)
	now := time.Unix(1, 0)
	action, err := Run(ctx, counterProgram, definition, dynamicdata.Call{Name: "add", Args: json.RawMessage(`{"amount":3}`), ID: "record-7"}, initial, true, now)
	if err != nil || string(action.State) != `{"count":5}` ||
		string(action.Data) != `{"id":"record-7","count":5}` ||
		len(action.InvalidatedQueries) != 1 || action.InvalidatedQueries[0] != "total" {
		t.Fatalf("action = %+v, %v", action, err)
	}
	query, err := Run(ctx, counterProgram, definition, dynamicdata.Call{Name: "total"}, action.State, false, now)
	if err != nil || string(query.Data) != `{"count":5}` || query.State != nil {
		t.Fatalf("query = %+v, %v", query, err)
	}
	isolation, err := Run(ctx, counterProgram, definition, dynamicdata.Call{Name: "isolation"}, initial, false, now)
	if err != nil || string(isolation.Data) != `{"os":"undefined","process":"undefined","fetch":"undefined","require":"undefined"}` {
		t.Fatalf("guest globals = %s, %v", isolation.Data, err)
	}
}

func TestScriptInterfaceVersion(t *testing.T) {
	const program = `const check = ctx => [ctx.version, Reflect.set(ctx, 'version', 7), ctx.version];
return {queries: {read: check}, actions: {write: ctx => ({state: ctx.state, data: check(ctx)})}};`
	def, err := Inspect(t.Context(), program)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []dynamicdata.Call{{Name: "read"}, {Name: "write", ID: "one"}} {
		result, err := Run(t.Context(), program, def, call, json.RawMessage("{}"), call.ID != "", time.Now())
		if err != nil || string(result.Data) != "[1,false,1]" {
			t.Fatalf("%s: %s %v", call.Name, result.Data, err)
		}
	}
}

func TestDynamicWorkerEnforcesDeadlineAndHeap(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct{ name, input string }{
		{"deadline", `while (true) {}`},
		{"heap", `const oversized = new ArrayBuffer(48 * 1024 * 1024);`},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := time.Now()
			_, err := Inspect(ctx, test.input+`return {queries:{total:()=>1}};`)
			if !errors.Is(err, dynamicdata.ErrOperationFailed) || time.Since(started) > 5*time.Second {
				t.Fatalf("budget not enforced after %v, %v", time.Since(started), err)
			}
			if _, err := Inspect(ctx, counterProgram); err != nil {
				t.Fatalf("worker unavailable after guest rejection: %v", err)
			}
		})
	}
}

func TestAsyncCapabilityReplay(t *testing.T) {
	const program = `return {queries:{q:()=>1},actions:{load:async ({state,now,actionCallId,tool})=>{
 const [a,b]=await Promise.all([tool.search("a"+Math.random()),tool.search("b"+Date.now())]);
 const page=await tool.fetch(a.results[0].url);
 return {state,data:[actionCallId,b.status,page.status]};
 }}}`
	def, err := Inspect(t.Context(), program)
	if err != nil {
		t.Fatal(err)
	}
	def.Capabilities = []dynamicdata.Capability{{Action: "load", Uses: []string{"search", "fetch"}}}
	out, err := Run(t.Context(), program, def, dynamicdata.Call{ID: "abc", Name: "load"}, json.RawMessage("{}"), true, time.Now())
	if err != nil || string(out.Data) != `["abc","ready","ready"]` {
		t.Fatalf("async failed %s %v", out.Data, err)
	}
}
