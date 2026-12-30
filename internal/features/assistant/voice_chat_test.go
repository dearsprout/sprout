package assistant

import (
	"reflect"
	"strings"
	"testing"

	catalog "github.com/dearsprout/sprout/internal/bootstrap/roles"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestVoiceChatModelAndSkillGuidance(t *testing.T) {
	skills, _ := skillFixture(t)
	grant := grantDispatchSkill(t, skills)
	for _, kind := range []chatdata.SessionKind{chatdata.SessionChat, chatdata.SessionSideChat} {
		w := traceWork("chat")
		w.SessionKind = kind
		key := catalog.Key(w)
		// Distinct models and skill grants catch a role mismatch even if two
		// agents happen to share the same tool registry.
		run := func(call string) []llm.Request {
			t.Helper()
			w.VoiceCallID = call
			store := &workStore{}
			script := replies(
				llm.Assistant("", llm.ToolCall{ID: "read", Name: "skill.read", Arguments: `{"id":"private-guide","path":"notes.md"}`}),
				llm.Assistant("finished"),
			)
			r := fixtureRuntime(store, script, skills, nil, toolspkg.New(store, skills, nil, nil, nil, nil), testAuthorizer(store))
			r.SetAgents(func() Registry {
				return Registry{
					key:         {Agent: agent.Agent{ID: key, Model: agent.Model{Ref: key}, Tools: []string{"*"}, Budget: agent.Budget{MaxSteps: 8}}, Skills: []string{grant.ID}},
					"scheduled": {Agent: agent.Agent{ID: "scheduled", Model: agent.Model{Ref: "background"}, Budget: agent.Budget{MaxSteps: 1}}},
				}
			})
			traceExecute(t, r, w, script, 2)
			if store.result != "finished" || store.last.SkillUses[grant.ID] != grant.Version {
				t.Fatal("skill use missing", store.failure)
			}
			return script.Requests
		}
		typed, voice := run(""), run("call")
		for i, q := range typed {
			if q.Model != key || !reflect.DeepEqual(q, voice[i]) {
				t.Fatalf("%s step %d: voice and typed model requests differ", key, i)
			}
		}
		var guidance strings.Builder
		for _, m := range voice[0].Messages {
			guidance.WriteString(m.Text())
		}
		if !strings.Contains(guidance.String(), grant.ID) {
			t.Fatalf("%s: missing dynamic skill guidance", key)
		}
	}
}
