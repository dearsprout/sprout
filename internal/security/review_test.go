package security

import (
	"context"
	"errors"
	c "github.com/dearsprout/sprout/internal/security/review"
	"testing"
	"time"
)

type fixture struct {
	d  c.Descriptor
	fn func(context.Context, c.Request) (c.CheckResult, error)
}

func (f fixture) Describe() c.Descriptor { return f.d }
func (f fixture) Review(ctx context.Context, r c.Request) (c.CheckResult, error) {
	if f.fn != nil {
		return f.fn(ctx, r)
	}
	return c.CheckResult{Disposition: c.Pass}, nil
}
func full() fixture {
	return fixture{d: c.Descriptor{ID: "base", Version: "1", Stages: []c.Stage{c.Input, c.ToolCalls, c.Generated, c.External, c.Outbound}, Timeout: time.Second, MaxInputBytes: 4096}}
}
func TestCoverageAndInvalidRegistration(t *testing.T) {
	for _, fs := range [][]c.Checker{{}, {full(), full()}, {fixture{d: c.Descriptor{ID: "x", Version: "1", Stages: []c.Stage{c.Input}, Timeout: time.Second, MaxInputBytes: 1024}}}} {
		if _, err := New(fs...); err == nil {
			t.Fatal("incomplete or duplicate configuration accepted")
		}
	}
}
func TestAdditionalCheckerCannotOverrideBlock(t *testing.T) {
	called := 0
	block := full()
	block.fn = func(context.Context, c.Request) (c.CheckResult, error) {
		return c.CheckResult{Disposition: c.Block}, nil
	}
	allow := full()
	allow.d.ID = "extension"
	allow.fn = func(context.Context, c.Request) (c.CheckResult, error) {
		called++
		return c.CheckResult{Disposition: c.Pass}, nil
	}
	s, err := New(block, allow)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.ReviewInput(t.Context(), c.ContentInput{Text: "data"})
	if err != nil || v.Disposition != c.Block || called != 0 {
		t.Fatal(v, err, called)
	}
	// An additional rejection is effective even after the base policy allows.
	allow.fn = nil
	block.d.ID = "extension"
	allow.d.ID = "base"
	s, err = New(allow, block)
	if err != nil {
		t.Fatal(err)
	}
	v, err = s.ReviewInput(t.Context(), c.ContentInput{Text: "data"})
	if err != nil || v.Disposition != c.Block || len(v.Checks) != 2 {
		t.Fatal(v, err)
	}
}
func TestEvidenceIsolationAndAuditScope(t *testing.T) {
	first := full()
	first.fn = func(_ context.Context, r c.Request) (c.CheckResult, error) {
		r.Outbound.Headers["Secret"] = "changed"
		return c.CheckResult{Disposition: c.Pass}, nil
	}
	second := full()
	second.d.ID = "second"
	second.fn = func(_ context.Context, r c.Request) (c.CheckResult, error) {
		if r.Outbound.Headers["Secret"] != "private" {
			t.Fatal("another checker mutated evidence")
		}
		return c.CheckResult{Disposition: c.Pass}, nil
	}
	s, err := New(first, second)
	if err != nil {
		t.Fatal(err)
	}
	scope := c.Scope{SessionID: "owned", WorkID: "work"}
	input := c.OutboundInput{URL: "https://example.org", Headers: map[string]string{"Secret": "private"}}
	v, err := s.ReviewOutbound(c.WithIdentity(t.Context(), scope), input)
	if err != nil || v.Disposition != c.Pass || input.Headers["Secret"] != "private" {
		t.Fatal(v, err, input)
	}
	if len(s.ReadAudit(scope)) != 2 || len(s.ReadAudit(c.Scope{SessionID: "other"})) != 0 {
		t.Fatal("audit crossed scope")
	}
	d := s.Describe()
	d[0].Stages[0] = "changed"
	if s.Describe()[0].Stages[0] != c.Input {
		t.Fatal("mutable registration")
	}
}
func TestTimeoutInvalidAndQuarantine(t *testing.T) {
	for _, fn := range []func(context.Context, c.Request) (c.CheckResult, error){
		func(context.Context, c.Request) (c.CheckResult, error) { return c.CheckResult{}, nil },
		func(context.Context, c.Request) (c.CheckResult, error) {
			return c.CheckResult{Disposition: c.Pass}, errors.New("failed")
		},
		func(ctx context.Context, _ c.Request) (c.CheckResult, error) {
			<-ctx.Done()
			return c.CheckResult{Disposition: c.Pass}, nil
		},
	} {
		f := full()
		f.d.Timeout = time.Millisecond
		f.fn = fn
		s, err := New(f)
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.ReviewInput(t.Context(), c.ContentInput{Text: "data"})
		if err == nil || v.Disposition == c.Pass {
			t.Fatal("failed open", v, err)
		}
	}
	f := full()
	f.fn = func(context.Context, c.Request) (c.CheckResult, error) {
		return c.CheckResult{Disposition: c.Quarantine}, nil
	}
	s, _ := New(f)
	if v, err := s.ReviewExternal(t.Context(), c.ExternalInput{ID: "page", Text: "data"}); err != nil || v.Disposition != c.Quarantine {
		t.Fatal(v, err)
	}
	if _, err := s.ReviewOutbound(t.Context(), c.OutboundInput{URL: "https://example.org"}); err == nil {
		t.Fatal("invalid outbound disposition")
	}
}

func TestCheckerFailureRemainsSecurityFailure(t *testing.T) {
	for _, cause := range []error{errors.New("provider body must stay private"), context.DeadlineExceeded, context.Canceled} {
		f := full()
		f.fn = func(context.Context, c.Request) (c.CheckResult, error) { return c.CheckResult{}, cause }
		s, err := New(f)
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.ReviewInput(t.Context(), c.ContentInput{Text: "input"})
		if !c.IsFailure(err) || !errors.Is(err, cause) || v.Disposition != c.Block {
			t.Fatalf("lost security failure classification: %+v %v", v, err)
		}
		if err.Error() == cause.Error() {
			t.Fatal("raw checker failure exposed")
		}
	}
}

func TestValidationDetailsReachScopedAudit(t *testing.T) {
	f := full()
	f.fn = func(context.Context, c.Request) (c.CheckResult, error) {
		return c.CheckResult{}, &c.Error{Purpose: "generated", Reason: "invalid_result", Detail: &c.ResultFailure{Stage: "generated", Field: "decision", Rule: "invalid_enum", OutputSHA256: "hash", OutputBytes: 42}}
	}
	s, err := New(f)
	if err != nil {
		t.Fatal(err)
	}
	scope := c.Scope{SessionID: "s", WorkID: "w"}
	_, err = s.ReviewGenerated(c.WithIdentity(t.Context(), scope), c.GeneratedInput{Text: "private"})
	if !c.IsFailure(err) {
		t.Fatal(err)
	}
	got := s.ReadAudit(scope)
	if len(got) != 1 || got[0].Validation.Rule != "invalid_enum" || got[0].Validation.Stage != "generated" {
		t.Fatal(got)
	}
	got[0].Validation.Rule = "changed"
	if s.ReadAudit(scope)[0].Validation.Rule != "invalid_enum" {
		t.Fatal("mutable audit")
	}
}

func TestConfiguredChecksSkipModelsButRetainWebChecks(t *testing.T) {
	off, on := false, true
	calls := []c.Stage{}
	f := full()
	f.fn = func(_ context.Context, r c.Request) (c.CheckResult, error) {
		calls = append(calls, r.Stage)
		return c.CheckResult{Disposition: c.Pass}, nil
	}
	s, err := NewWithChecks(c.Checks{ModelInput: &off, ModelReasoning: &off, ToolInput: &off, ModelOutput: &off, ToolOutput: &off, QuotedContent: &off, WebContent: &on, NetworkEgress: &on}, f)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []c.Request{{Stage: c.Input}, {Stage: c.ToolCalls}, {Stage: c.Generated, Generated: &c.GeneratedInput{Reasoning: true}}, {Stage: c.Generated, Generated: &c.GeneratedInput{}}, {Stage: c.External, External: &c.ExternalInput{Source: c.ToolSource}}, {Stage: c.External, External: &c.ExternalInput{Source: c.QuotedSource}}} {
		v, err := s.review(t.Context(), r)
		if err != nil || !v.Skipped || v.Disposition != c.Pass {
			t.Fatal(v, err)
		}
	}
	if len(calls) != 0 {
		t.Fatal(calls)
	}
	for _, request := range []c.Request{{Stage: c.External, External: &c.ExternalInput{Source: c.WebSource}}, {Stage: c.Outbound}, {Stage: c.External, External: &c.ExternalInput{}}} {
		v, err := s.review(t.Context(), request)
		if err != nil || v.Skipped {
			t.Fatal(v, err)
		}
	}
	if len(calls) != 3 {
		t.Fatal(calls)
	}
}
