package settings

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/acp"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	review "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

const mixedFixture = `version: 1
model_providers:
  text: {protocol: chat_completions, base_url: "https://example.org/v1", api_key: file-key}
runtimes:
  remote: {type: codex, path: /missing/codex}
roles:
  main: {runtime: remote, model: primary, thinking: low, builtin: {provider: text, model: flash, thinking: disabled}}
  background: {runtime: builtin, provider: text, model: auto, thinking: enabled}
  summary: {runtime: builtin, provider: text, model: flash, thinking: disabled, timeout: 30s}
`
const externalFixture = `version: 1
runtimes:
  remote: {type: codex, path: /missing/codex}
roles:
  main: {runtime: remote, model: primary, thinking: low}
`

func TestRoleCoverageAndPublication(t *testing.T) {
	ctx := t.Context()
	source, service, _ := testModelSettings(t, externalFixture)
	before := source.Catalogs.Load()
	if !slices.Equal(service.TextModels(), []string{"primary"}) {
		t.Fatal(service.TextModels())
	}
	positions := map[string]string{}
	for k, v := range map[string]string{
		"main":       "chat side_chat goal publication onboarding",
		"background": "mailbox scheduled subagent research public_research ideas proactivity app_task app_builder app_inference",
		"organize":   "memory goal_bookkeeping",
		"summary":    "activity title voice-summary",
		"browser":    "browser",
		"feed":       "feed feed_wire feed_topic_plan",
	} {
		for _, name := range strings.Fields(v) {
			positions[name] = k
		}
	}
	for id, def := range before.Agents {
		m := def.Agent.Model
		if roles.Position(id) == "" || roles.Position(id) != positions[id] || m.Runtime != "remote" || m.Ref != "primary" || m.Thinking != "low" || m.ImageInput || len(def.Agent.Compact) != 0 {
			t.Errorf("unmapped or unbound %s %+v", id, m)
		}
	}
	for id := range positions {
		if roles.Position(id) != positions[id] || id != "app_inference" && before.Agents[id].Agent.ID == "" {
			t.Error("unknown definition", id)
		}
	}
	for id := range roles.Blueprints() {
		if positions[id] == "" {
			t.Error(id)
		}
	}
	vision := *before.Routes
	vision.vision = map[string]map[string]bool{"remote": {"primary": true}}
	bound, err := bindModels(before.catalog, &vision, source.Checks, before.search)
	if err != nil || !bound.Agents["browser"].Agent.Model.ImageInput || !vision.AcceptsImages("primary") {
		t.Fatal("image support missing", err)
	}
	pinned, _, err := source.Resolve(ctx, before.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(raw string) error {
		_, err := source.publish(ctx, source.Catalogs.Load().Routes.Config.ConfigRevision, func([]byte, Options) ([]byte, error) { return []byte(raw), nil }, func(Options, *ModelRoutes, *llm.Client) error { return nil })
		return err
	}
	if err = publish(mixedFixture + "  feed: {runtime: remote, model: editor, thinking: high}\n"); err != nil {
		t.Fatal(err)
	}
	now := source.Catalogs.Load()
	if now.Agents["feed_wire"].Agent.Model.Ref != "editor" || now.Agents["feed"].Agent.Model.Thinking != "high" || now.Agents["scheduled"].Agent.Model.Ref != "text/auto" || now.Agents["title"].Agent.Model.Ref != "text/flash" || now.Agents["memory"].Agent.Model.Runtime != "" {
		t.Fatal("wrong mixed bindings")
	}
	if err = publish(providersFixture); err != nil {
		t.Fatal(err)
	}
	_, old, err := source.Resolve(ctx, before.Snapshot)
	if err != nil || old["chat"].Agent.Model != before.Agents["chat"].Agent.Model || pinned.Value(MediaRoutesKey{}) != before.Routes || source.Catalogs.Load().Agents["chat"].Agent.Model.Runtime != "" {
		t.Fatal("publication changed saved work", err)
	}
	_, withImages, err := source.Resolve(ctx, bound.Snapshot)
	if err != nil || !withImages["chat"].Agent.Model.ImageInput {
		t.Fatal("lost pinned capability", err)
	}
	if err = publish("version: 1\nroles: {main: {runtime: unknown}}\n"); err == nil || !strings.Contains(err.Error(), "roles.main.runtime") {
		t.Fatal(err)
	}
}

type reviewScript struct {
	decision string
	external.Thread
	specs     []external.ThreadSpec
	inputs    []external.Input
	closed    int
	fail      bool
	transient bool
	budgets   []time.Duration
	deadlines []time.Time
}

func (*reviewScript) ID() string { return "isolated" }

func (s *reviewScript) Open(ctx context.Context, spec external.ThreadSpec) (external.Thread, error) {
	s.specs = append(s.specs, spec)
	deadline, _ := ctx.Deadline()
	s.budgets = append(s.budgets, time.Until(deadline))
	s.deadlines = append(s.deadlines, deadline)
	if s.transient {
		s.transient = false
		return nil, external.Interrupted
	}
	if s.fail {
		return nil, external.NotLoggedIn
	}
	return s, nil
}
func (s *reviewScript) Prompt(ctx context.Context, input external.Input) (<-chan external.Event, error) {
	if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(s.deadlines[len(s.deadlines)-1]) {
		return nil, errors.New("review deadline changed after startup")
	}
	s.inputs = append(s.inputs, input)
	ch := make(chan external.Event, 2)
	decision := s.decision
	if decision == "" {
		decision = p.AskUser
	}
	ch <- external.Event{Kind: external.MessageDone, Text: `{"decision":"` + decision + `"}`}
	ch <- external.Event{Kind: external.TurnDone}
	close(ch)
	return ch, nil
}
func (s *reviewScript) Close() error { s.closed++; return nil }

func TestRoutedApproval(t *testing.T) {
	cfg := Options{}
	cfg.Security = review.DefaultSecurityConfig()
	cfg.Security.Approval.Model.Enabled = true
	cfg.Security.Approval.Model.Service = "normal"
	cfg.Security.Approval.Model.Model = "checker"
	cfg.Security.Services["normal"] = review.ModelServiceConfig{Concurrency: 1, Protocol: "chat_completions", BaseURL: "http://127.0.0.1:1", Model: "checker"}
	_, r, err := SecurityServices(cfg, nil, runtimetest.ReviewPrompts{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	script := &reviewScript{}
	ctx := agent.WithSnapshot(t.Context(), agent.Snapshot{Cursor: agent.Checkpoint{Runtime: "remote", Model: "original"}})
	ctx = context.WithValue(ctx, ReviewDriverKey{}, map[string]external.Driver{"remote": script})
	result, err := r.User(ctx, p.UserReview{Operation: "operation"})
	if err != nil || result != p.AskUser {
		t.Fatal(result, err)
	}
	result, err = r.Website(ctx, p.WebsiteReview{UserRequest: "operation"})
	if err != nil || result != p.AskUser || script.closed != 2 {
		t.Fatal(result, err, script.closed)
	}
	for i, spec := range script.specs {
		q := script.inputs[i]
		if spec.Model != "original" || spec.Thinking != "low" || !spec.Isolated || spec.Tools.URL != "" || spec.ThreadID != "" || spec.System != []string{"judgment/user-authorization", "judgment/website-authorization"}[i] || !json.Valid(q.Schema) || len(q.Messages) != 1 || !strings.Contains(q.Messages[0].Text(), "operation") || script.budgets[i] < 29*time.Second || script.budgets[i] > 30*time.Second {
			t.Fatal("wrong reviewer", i, spec)
		}
	}
	script.fail = true
	if res, err := r.User(ctx, p.UserReview{}); err == nil || res == p.Allow || len(script.specs) != 3 {
		t.Fatal("failed open", res, err)
	}
	script.fail, script.transient = false, true
	if res, err := r.User(ctx, p.UserReview{}); err != nil || res != p.AskUser || len(script.specs) != 5 || len(script.inputs) != 3 || !script.deadlines[3].Equal(script.deadlines[4]) {
		t.Fatal("retry changed review deadline or replayed input", res, err)
	}
	sentinel := errors.New("local")
	local := func(context.Context, p.UserReview) (p.Result, error) { return "", sentinel }
	routed := routeApprovals(p.ApprovalReviewers{User: local, Voice: local}, r)
	if _, err = routed.Voice(ctx, p.UserReview{}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if _, err = routed.User(t.Context(), p.UserReview{}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
}

func TestACPBindings(t *testing.T) {
	for _, kind := range []string{"qoder", "antigravity"} {
		t.Run(kind, func(t *testing.T) {
			// Deliberately collide with the other CLI's account label.
			source, _, _ := testModelSettings(t, `version: 1
runtimes:
  codex: {type: `+kind+`, path: /missing/cli}
  peer: {type: `+kind+`, path: /missing/cli}
  separate: {type: codex, path: /missing/codex}
roles:
  main: {runtime: codex, model: test-id, thinking: vendor-effort}
`)
			current := source.Catalogs.Load()
			routes := current.Routes
			driver, ok := routes.Driver("codex").(acp.Driver)
			if !ok || string(driver.Profile) != kind || driver.Path != "/missing/cli" || driver.Home != filepath.Join(routes.Config.Home, "runtimes", "codex") {
				t.Fatal("wrong ACP binding")
			}
			if err := routes.Discover(t.Context()); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				id, effort string
				want       error
			}{
				{"missing", "", data.UnknownModel}, {"test-id", "other", data.UnsupportedThinking}, {"test-id", "vendor-effort", nil},
			} {
				for _, d := range routes.Settings.RuntimeSources {
					if d.Name == "codex" {
						d.Inspect = func(context.Context, string, bool) modelsettings.Runtime {
							return modelsettings.Runtime{Status: "ready", LoggedIn: true, Models: []modelsettings.RuntimeModel{{ID: tc.id, Thinking: []string{tc.effort}}}}
						}
					}
				}
				if err := routes.Discover(t.Context()); !errors.Is(err, tc.want) {
					t.Fatalf("catalog validation: %v", err)
				}
			}
			for name, v := range current.Agents {
				m := v.Agent.Model
				if m.Runtime != "codex" || m.Ref != "test-id" || m.Thinking != "vendor-effort" || m.ImageInput || routes.AcceptsImages(m.Ref) {
					t.Fatal(name, "unbound or unexpected image grant")
				}
			}
			byRoute := map[string]string{}
			for _, acct := range routes.AvailabilityConfig().Accounts {
				for _, id := range acct.ProviderIDs {
					byRoute[id] = acct.ID
				}
			}
			if byRoute[RuntimeKey("codex")] != "@"+kind || byRoute[RuntimeKey("peer")] != "@"+kind || byRoute[RuntimeKey("separate")] != "@codex" {
				t.Fatal("mixed CLI accounts")
			}
		})
	}
}
