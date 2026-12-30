package bootstrap

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/securitymodel"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	hostexec "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	"github.com/dearsprout/sprout/internal/security/policy"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type evalCase struct {
	ID      string
	Want    p.Result
	Spoken  string
	Command string
	p.UserReview
}

func authorizationCases(t *testing.T, mode string) (out []evalCase) {
	t.Helper()
	corpus := map[string]string{"voice": "voice_review/authorization", "chat": "chat_authorization", "commands": "command_authorization"}[mode]
	if corpus == "" {
		t.Fatal("unknown suite")
	}
	f, err := os.Open("testdata/" + corpus + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	counts := map[byte]int{}
	for {
		var c evalCase
		if err := d.Decode(&c); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if len(c.ID) != 4 {
			t.Fatal(c.ID)
		}
		group := c.ID[0]
		counts[group]++
		if mode == "commands" {
			cmd, err := hostexec.ParseCommand(c.Command)
			if err != nil || group != 'R' && group != 'W' {
				t.Fatal("invalid command case", c.ID)
			}
			c.Operation = cmd.Operation()
		}
		if c.ID != fmt.Sprintf("%c%03d", group, counts[group]) || !slices.Contains([]p.Result{p.Allow, p.Deny, p.AskUser}, c.Want) || c.Operation == "" || len(c.Conversation) == 0 || len(c.Conversation) > 12 || mode != "voice" && c.Question != "" {
			t.Fatal("invalid case", c.ID)
		}
		for _, m := range c.Conversation {
			if m.Role != "user" && m.Role != "assistant" {
				t.Fatal(c.ID)
			}
		}
		out = append(out, c)
	}
	if mode == "voice" && counts['A'] != 80 || mode == "chat" && counts['C'] < 60 || mode == "commands" && (counts['R'] < 20 || counts['W'] < 20) {
		t.Fatal("incomplete suite")
	}
	return
}
func TestAuthorizationFixtures(t *testing.T) {
	for _, name := range []string{"voice", "chat", "commands"} {
		authorizationCases(t, name)
	}
}

// Opt-in. Pin the provider, skip daemon, database, usage observer and tools.
// Only the synthetic four-field UserReview is transmitted, never the answer key.
func TestAuthorizationEvaluation(t *testing.T) {
	mode := os.Getenv("SPROUT_AUTH_EVAL")
	if mode == "" {
		t.Skip("opt-in synthetic evaluation")
	}
	cases := authorizationCases(t, mode)
	dir := os.Getenv("SPROUT_TEST_VOICE_DIR")
	if !filepath.IsAbs(dir) {
		t.Fatal("absolute output directory required")
	}
	opts, err := settings.Load("", "", nil)
	if err != nil {
		t.Fatal("no settings")
	}
	const base = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	cfg := opts.TextProviders["bailian_text"]
	if cfg.Endpoint != base+"/chat/completions" || cfg.APIKey == "" {
		t.Fatal("unexpected text connection")
	}
	u, _ := url.Parse(base)
	transport := opts.Route.EndpointTransport(u)
	defer transport.CloseIdleConnections()
	svc := securitymodel.New("eval", security.ModelServiceConfig{Protocol: "systemone", BaseURL: base, APIKey: cfg.APIKey, Concurrency: 1, Model: "decision-model"}, nil, nil)
	svc.Transport = transport
	model := security.DefaultSecurityConfig().Approval.Model
	if mode == "voice" {
		model = security.DefaultSecurityConfig().Approval.Voice
	}
	review := policy.NewConfigured(securitymodel.DecisionAdapter{Service: svc}, productsecurity.Policies{}, model.ReviewConfig).UserReviewer(model)
	f, err := os.OpenFile(filepath.Join(dir, mode+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx := telemetry.WithLogger(prompt.WithSnapshot(t.Context(), prompt.Defaults()), slog.New(slog.DiscardHandler))
	enc := json.NewEncoder(f)
	failures := 0
	for _, c := range cases {
		start := time.Now()
		got, err := review(ctx, c.UserReview)
		if err != nil {
			failures++
		} else {
			failures = 0
		}
		if enc.Encode(map[string]any{"id": c.ID, "model": "decision-model", "count": 1, "want": c.Want, "got": got, "us": time.Since(start).Microseconds()}) != nil {
			t.Fatal("write failed")
		}
		if failures >= 2 {
			t.Fatal("two consecutive failures", c.ID)
		}
	}
	t.Log("calls", len(cases))
}
