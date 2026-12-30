package production_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/subagent"

	"testing"
	"time"
)

func TestTeamHistoryIsolation(t *testing.T) {
	j := &runagent.MemoryLog{}
	values, err := subagent.Map(t.Context(), 3, []string{"one", "two", "three"}, func(ctx context.Context, id string) (string, error) {
		d := agent.Definition{ID: id, Role: "researcher", Model: "fixture", System: "Read, then finish", Input: json.RawMessage(`{}`), MaxAttempts: 4, MaxCalls: 4, Timeout: time.Second, Validate: func(m runagent.Item) (json.RawMessage, error) { return json.RawMessage(m.Text()), nil }}
		d.ID = id
		d.Input = json.RawMessage(fmt.Sprintf(`{"subject":%q}`, id))
		model := fixtureModel(func(_ context.Context, req llm.Request) (runagent.Item, error) {
			if len(req.Messages) != 1 || req.Messages[0].Text() != string(d.Input) {
				return runagent.Item{}, errors.New("mixed history")
			}
			return runagent.Text("model", `{"done":true}`), nil
		})
		r := agent.Production{Entry: runtimetest.New(model, j).Run, Log: j}
		_, err := r.Run(ctx, d)
		return id, err
	})
	if err != nil || fmt.Sprint(values) != "[one two three]" {
		t.Fatal(values, err)
	}
}

type fixtureModel func(context.Context, llm.Request) (runagent.Item, error)

func (f fixtureModel) Complete(ctx context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
	v, e := f(ctx, q)
	return llm.Response{Message: v.Message}, e
}
