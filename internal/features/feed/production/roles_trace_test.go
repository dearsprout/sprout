package production

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestEditorialRoleTraces(t *testing.T) {
	for _, role := range []string{"assignment_desk", "pulse_picker", "taste_editor", "topic_planner", "wire_desk", "correspondent", "bureau", "editor", "writer", "reporter"} {
		t.Run(role, func(t *testing.T) {
			d := definition()
			d.Role = role
			d.System = "assignment for " + role
			d.ID = "assignment"
			m := &llmtest.Script{}
			add := func(msg llm.Message) {
				m.Replies = append(m.Replies, llmtest.Reply{Response: llm.Response{Message: msg}})
			}
			calls := 0
			switch role {
			case "assignment_desk", "pulse_picker", "taste_editor", "topic_planner":
				d.MaxCalls = 0
				add(llm.Assistant(`{"done":true}`))
			default:
				d.TerminalTool = "feed.finish_step"
				d.Tools = []Tool{{Schema: llm.Tool{Name: d.TerminalTool}}, {Schema: llm.Tool{Name: "feed.read_file"}, ReplaySafe: true, Run: func(ctx context.Context, c tool.Call) (string, error) { calls++; return "verified", nil }}}
				d.Validate = func(it runagent.Item) (json.RawMessage, error) {
					c := it.Calls()
					if len(c) != 1 || c[0].Name != d.TerminalTool || c[0].Arguments != `{"done":true}` {
						return nil, errors.New("missing submission")
					}
					return json.RawMessage(c[0].Arguments), nil
				}
				add(llm.Assistant("", llm.ToolCall{Name: "feed.read_file", ID: "read", Arguments: "{}"}))
				add(llm.Assistant("", llm.ToolCall{Name: d.TerminalTool, ID: "submit", Arguments: `{"done":true}`}))
			}
			j := &journal{}
			for i := 0; i < 2; i++ {
				seat := Session{ID: "desk", Role: role, Production: fixtureProduction(j, m)}
				result, err := seat.Run(t.Context(), d)
				if err != nil || string(result) != `{"done":true}` {
					t.Fatalf("pass %d result %s error %v", i, result, err)
				}
			}
			if len(m.Replies) > 0 || m.Requests[0].System != d.System {
				t.Fatal("unconsumed script or missing role")
			}
			if d.MaxCalls == 0 {
				if len(m.Requests) != 1 || len(m.Requests[0].Tools) != 0 {
					t.Fatal("unexpected dispatch")
				}
			} else {
				if calls != 1 || len(m.Requests) != 2 {
					t.Fatal(calls, len(m.Requests))
				}
				history := m.Requests[1].Messages
				if last := history[len(history)-1]; last.Role != "tool" || last.Text() != "verified" {
					t.Fatal("missing read receipt", last)
				}
			}
		})
	}
}
