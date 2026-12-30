// Package security assembles replaceable host security checkers. It has no
// product, transport, storage, or provider implementation dependencies.
package security

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"log/slog"
	"slices"
	"sync"
	"time"
)

type registered struct {
	checker    contract.Checker
	descriptor contract.Descriptor
}
type Service struct {
	logger   *slog.Logger
	checks   contract.Checks
	checkers []registered
	mu       sync.Mutex
	audit    []Audit
}

// Audit deliberately excludes policy output, reasons, URLs, headers and content.
type Audit struct {
	Validation                                    contract.ResultFailure
	ID                                            string
	Scope                                         contract.Scope
	Stage                                         contract.Stage
	EvidenceSHA256, CheckerID, Version, ErrorKind string
	Disposition                                   contract.Disposition
	Duration                                      time.Duration
	At                                            time.Time
}

func New(checkers ...contract.Checker) (*Service, error) {
	return NewWithChecks(contract.Checks{}, checkers...)
}
func NewWithChecks(checks contract.Checks, checkers ...contract.Checker) (*Service, error) {
	s := &Service{checks: checks}
	ids := map[string]bool{}
	covered := map[contract.Stage]bool{}
	for _, c := range checkers {
		if c == nil {
			return nil, fmt.Errorf("nil security checker")
		}
		if validator, ok := c.(interface{ Validate() error }); ok {
			if err := validator.Validate(); err != nil {
				return nil, err
			}
		}
		d := c.Describe()
		if d.ID == "" || d.Version == "" || ids[d.ID] || d.Timeout <= 0 || d.MaxInputBytes <= 0 || len(d.Stages) == 0 {
			return nil, fmt.Errorf("invalid security checker descriptor: %s", d.ID)
		}
		ids[d.ID] = true
		for _, stage := range d.Stages {
			switch stage {
			case contract.Input, contract.ToolCalls, contract.Generated, contract.External, contract.Outbound:
				covered[stage] = true
			default:
				return nil, fmt.Errorf("unknown security stage %q", stage)
			}
		}
		d.Stages = slices.Clone(d.Stages)
		d.PolicyIDs = slices.Clone(d.PolicyIDs)
		s.checkers = append(s.checkers, registered{c, d})
	}
	for _, stage := range []contract.Stage{contract.Input, contract.ToolCalls, contract.Generated, contract.External, contract.Outbound} {
		if requiredStage(checks, stage) && !covered[stage] {
			return nil, fmt.Errorf("required security stage unavailable: %s", stage)
		}
	}
	return s, nil
}
func (s *Service) Describe() []contract.Descriptor {
	out := make([]contract.Descriptor, 0, len(s.checkers))
	for _, c := range s.checkers {
		d := c.descriptor
		d.Stages = slices.Clone(d.Stages)
		d.PolicyIDs = slices.Clone(d.PolicyIDs)
		out = append(out, d)
	}
	return out
}

// Health checks installed coverage, not remote model reachability; it never
// spends tokens or silently reports a remote probe as successful.
func (s *Service) Health() error {
	if s == nil {
		return &contract.Error{Purpose: "configuration", Reason: "unavailable"}
	}
	return nil
}
func (s *Service) ReadAudit(scope contract.Scope) []Audit {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Audit{}
	for _, a := range s.audit {
		if a.Scope == scope {
			out = append(out, a)
		}
	}
	return out
}
func (s *Service) review(ctx context.Context, r contract.Request) (out contract.Review, failure error) {
	if s != nil && s.logger != nil {
		ctx = telemetry.WithLogger(ctx, s.logger)
	}
	out = contract.Review{ID: rand.Text(), Stage: r.Stage}
	if err := s.Health(); err != nil {
		return out, err
	}
	r.Scope = contract.Identity(ctx)
	raw, err := json.Marshal(r)
	if err != nil {
		return out, err
	}
	digest := sha256.Sum256(raw)
	out.EvidenceSHA256 = hex.EncodeToString(digest[:])
	out.Disposition = contract.Pass
	if !s.checks.Enabled(r) {
		out.Skipped = true
		telemetry.Logger(ctx).InfoContext(ctx, "security review skipped", "stage", r.Stage, "reason", "disabled_by_configuration", "source", externalSource(r))
		return out, nil
	}
	for _, entry := range s.checkers {
		d := entry.descriptor
		if !slices.Contains(d.Stages, r.Stage) {
			continue
		}
		started := time.Now()
		// Give each checker an isolated copy: a plugin cannot mutate the evidence
		// seen by the next checker or the caller's actual tool request.
		var copy contract.Request
		if err = json.Unmarshal(raw, &copy); err != nil {
			return out, err
		}
		var result contract.CheckResult
		if len(raw) > d.MaxInputBytes {
			err = &contract.Error{Purpose: string(r.Stage), Reason: "input_budget_exceeded"}
		} else {
			call, cancel := context.WithTimeout(ctx, d.Timeout)
			result, err = entry.checker.Review(call, copy)
			if err == nil {
				err = call.Err()
			}
			cancel()
		}
		result.CheckerID = d.ID
		result.Version = d.Version
		result.Duration = time.Since(started)
		if err == nil && result.Disposition != contract.Pass && result.Disposition != contract.Block && !(r.Stage == contract.External && result.Disposition == contract.Quarantine) {
			err = &contract.Error{Purpose: string(r.Stage), Reason: "invalid_result"}
		}
		reason := ""
		if err != nil {
			reason = "check_failed"
			var e *contract.Error
			switch {
			case errors.Is(err, context.Canceled):
				reason = "cancelled"
			case errors.Is(err, context.DeadlineExceeded):
				reason = "timeout"
			case errors.As(err, &e):
				reason = e.Reason
			}
			result.Disposition = contract.Block
			if !contract.IsFailure(err) {
				err = &contract.Error{Purpose: string(r.Stage), Reason: reason, Cause: err}
			}
		}
		var validation contract.ResultFailure
		var checkError *contract.Error
		if errors.As(err, &checkError) && checkError.Detail != nil {
			validation = *checkError.Detail
		}
		a := Audit{Validation: validation, ID: out.ID, Scope: r.Scope, Stage: r.Stage, EvidenceSHA256: out.EvidenceSHA256, CheckerID: d.ID, Version: d.Version, Disposition: result.Disposition, ErrorKind: reason, Duration: result.Duration, At: time.Now().UTC()}
		s.mu.Lock()
		if len(s.audit) == 256 {
			s.audit = append(s.audit[:0], s.audit[1:]...)
		}
		s.audit = append(s.audit, a)
		s.mu.Unlock()
		telemetry.Logger(ctx).InfoContext(ctx, "security review finished", "review_id", out.ID, "stage", r.Stage, "source", externalSource(r), "checker", d.ID, "version", d.Version, "disposition", result.Disposition, "security_scope_session", r.Scope.SessionID, "security_scope_work", r.Scope.WorkID, "evidence_sha256", out.EvidenceSHA256, "duration_ms", result.Duration.Milliseconds(), "error_kind", reason, "validation_stage", validation.Stage, "validation_field", validation.Field, "validation_rule", validation.Rule, "output_sha256", validation.OutputSHA256, "output_bytes", validation.OutputBytes)
		out.Checks = append(out.Checks, result)
		if err != nil {
			out.Disposition = contract.Block
			return out, err
		}
		if result.Disposition != contract.Pass {
			out.Disposition = result.Disposition
			return out, nil
		}
	}
	return out, nil
}
func (s *Service) ReviewInput(c context.Context, r contract.ContentInput) (contract.Review, error) {
	return s.review(c, contract.Request{Stage: contract.Input, Input: &r})
}
func (s *Service) ReviewGenerated(c context.Context, r contract.GeneratedInput) (contract.Review, error) {
	return s.review(c, contract.Request{Stage: contract.Generated, Generated: &r})
}
func (s *Service) ReviewToolCalls(c context.Context, r contract.ToolInput) (contract.Review, error) {
	return s.review(c, contract.Request{Stage: contract.ToolCalls, Tools: &r})
}
func (s *Service) ReviewExternal(c context.Context, r contract.ExternalInput) (contract.Review, error) {
	return s.review(c, contract.Request{Stage: contract.External, External: &r})
}
func (s *Service) ReviewOutbound(c context.Context, r contract.OutboundInput) (contract.Review, error) {
	return s.review(c, contract.Request{Stage: contract.Outbound, Outbound: &r})
}

var _ contract.Reviewers = (*Service)(nil)

func externalSource(r contract.Request) contract.ExternalSource {
	if r.External != nil {
		return r.External.Source
	}
	return ""
}

func requiredStage(c contract.Checks, stage contract.Stage) bool {
	switch stage {
	case contract.Generated:
		return c.Enabled(contract.Request{Stage: stage, Generated: &contract.GeneratedInput{}}) || c.Enabled(contract.Request{Stage: stage, Generated: &contract.GeneratedInput{Reasoning: true}})
	case contract.External:
		for _, source := range []contract.ExternalSource{contract.WebSource, contract.ToolSource, contract.QuotedSource} {
			if c.Enabled(contract.Request{Stage: stage, External: &contract.ExternalInput{Source: source}}) {
				return true
			}
		}
		return false
	default:
		return c.Enabled(contract.Request{Stage: stage})
	}
}

func (s *Service) SetAuditLogger(log *slog.Logger) { s.logger = log }
