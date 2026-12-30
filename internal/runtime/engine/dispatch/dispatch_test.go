package dispatch

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/agent"
)

type engineFunc agent.Entry

func (f engineFunc) Run(ctx context.Context, a *agent.Agent, in agent.RunInput, sink agent.EventSink) (agent.RunResult, error) {
	return f(ctx, a, in, sink)
}

func TestEntrySelectsEngineForEachRole(t *testing.T) {
	var calls []string
	engine := func(name string) agent.Engine {
		return engineFunc(func(context.Context, *agent.Agent, agent.RunInput, agent.EventSink) (agent.RunResult, error) {
			calls = append(calls, name)
			return agent.RunResult{}, nil
		})
	}
	routes := map[string]string{"a": "one", "b": "two", "c": "missing"}
	entry := Entry(map[string]agent.Engine{"one": engine("one"), "two": engine("two")}, func(role string) string { return routes[role] }, nil)
	for _, role := range []string{"b", "a", "b"} {
		if _, err := entry(t.Context(), &agent.Agent{ID: role}, agent.RunInput{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err := entry(t.Context(), &agent.Agent{ID: "c"}, agent.RunInput{}, nil)
	if err == nil || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("missing engine: %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"two", "one", "two"}) {
		t.Fatal(calls)
	}
}

func TestEntryPreservesRunAndEvents(t *testing.T) {
	ctx := t.Context()
	a := &agent.Agent{ID: "a"}
	in := agent.RunInput{RunID: "run", Model: "m", Input: []agent.Item{agent.Text("user", "question")}, Labels: map[string]string{"k": "v"}}
	out := agent.RunResult{Status: "waiting", Wait: &agent.Wait{Kind: "input", Ref: "ref"}}
	event := agent.Event{Kind: agent.TextDelta, Text: "delta", Seq: 4, RunID: in.RunID}
	stop := errors.New("stop")
	engine := engineFunc(func(gotCtx context.Context, gotAgent *agent.Agent, gotIn agent.RunInput, sink agent.EventSink) (agent.RunResult, error) {
		if gotCtx != ctx || gotAgent != a || !reflect.DeepEqual(gotIn, in) {
			t.Fatal("run input changed")
		}
		return out, sink(event)
	})
	entry := Entry(map[string]agent.Engine{"one": engine}, func(string) string { return "one" }, nil)
	var events []agent.Event
	got, err := entry(ctx, a, in, func(e agent.Event) error { events = append(events, e); return stop })
	if err != stop || !reflect.DeepEqual(got, out) || !reflect.DeepEqual(events, []agent.Event{event}) {
		t.Fatalf("got %+v, %v, events %+v", got, err, events)
	}
}

func TestSavedRuntimeWins(t *testing.T) {
	log := &agent.MemoryLog{}
	selected := "replacement"
	registry := map[string]agent.Engine{}
	for _, name := range []string{"builtin", "first", selected} {
		registry[name] = engineFunc(func(context.Context, *agent.Agent, agent.RunInput, agent.EventSink) (agent.RunResult, error) {
			return agent.RunResult{Status: agent.RunStatus(name)}, nil
		})
	}
	entry := Entry(registry, func(string) string { return selected }, log)
	for _, name := range []string{"", "first", "removed"} {
		id := "job-" + name
		in := agent.RunInput{RunID: id}
		if err := log.Commit(t.Context(), in.Lease, id, nil, agent.Checkpoint{Runtime: name}); err != nil {
			t.Fatal(err)
		}
		got, err := entry(t.Context(), &agent.Agent{Model: agent.Model{Runtime: selected}}, in, nil)
		if name == "removed" {
			if err == nil || !strings.Contains(err.Error(), "removed") {
				t.Fatal(err)
			}
			continue
		}
		want := name
		if want == "" {
			want = "builtin"
		}
		if err != nil || string(got.Status) != want {
			t.Fatal(got.Status, err)
		}
		in.Volatile = true
		got, err = entry(t.Context(), nil, in, nil)
		if err != nil || string(got.Status) != selected {
			t.Fatal(got.Status, err)
		}
	}
}

func TestDefinitionPinsEngineAndModel(t *testing.T) {
	for _, name := range []string{"builtin", "other"} {
		e := Entry(map[string]agent.Engine{name: engineFunc(func(_ context.Context, a *agent.Agent, in agent.RunInput, _ agent.EventSink) (agent.RunResult, error) {
			if a.Model.Ref != "pinned" || in.Model != "" || in.Thinking != "" {
				t.Fatal(a.Model, in)
			}
			return agent.RunResult{}, nil
		})}, func(string) string { return "wrong" }, nil)
		if _, err := e(t.Context(), &agent.Agent{Model: agent.Model{Runtime: name, Ref: "pinned"}}, agent.RunInput{Model: "parent", Thinking: "disabled"}, nil); err != nil {
			t.Fatal(err)
		}
	}
}
