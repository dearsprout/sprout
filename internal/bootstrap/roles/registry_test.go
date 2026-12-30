package roles

import (
	"context"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type categoryEngine struct{}

func (categoryEngine) Run(ctx context.Context, _ *agent.Agent, _ agent.RunInput, _ agent.EventSink) (agent.RunResult, error) {
	return agent.RunResult{Final: []agent.Item{agent.Text("model", llm.Category(ctx))}}, nil
}

func TestEntryPreservesUsageCategory(t *testing.T) {
	run := Entry(categoryEngine{})
	for _, tc := range []struct{ role, category, want string }{
		{"first", "", "first"},
		{"second", "phase", "phase"},
	} {
		ctx := llm.WithCategory(t.Context(), tc.category)
		out, err := run(ctx, &agent.Agent{ID: tc.role}, agent.RunInput{}, nil)
		if err != nil || len(out.Final) != 1 || out.Final[0].Text() != tc.want {
			t.Fatalf("role %q: got %+v, %v, want category %q", tc.role, out, err, tc.want)
		}
	}
}
