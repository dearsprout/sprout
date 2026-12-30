// Package securitymodel owns model I/O and bounded service resources; policies
// and permission decisions remain in internal/security.
package securitymodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	security "github.com/dearsprout/sprout/internal/security/review"
)

type Service struct {
	Transport        http.RoundTripper
	ProviderID       string
	Observer         llm.Observer
	DecodeUsage      func(json.RawMessage) llm.Usage
	name             string
	cfg              security.ModelServiceConfig
	slots, admission chan struct{}
	generator        security.Model
	log              *slog.Logger
}

func New(name string, cfg security.ModelServiceConfig, log *slog.Logger, generator security.Model) *Service {
	return &Service{generator: generator, name: name, cfg: cfg, slots: make(chan struct{}, cfg.Concurrency), admission: make(chan struct{}, cfg.Concurrency+cfg.QueueCapacity), log: log}
}

func (s *Service) invoke(ctx context.Context, usage *llm.Usage, fn func(context.Context) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	started := time.Now()
	call := security.CurrentReviewCall(ctx)
	if call.QueueTimeout <= 0 || call.InferenceTimeout <= 0 {
		return errors.New("missing security call budget")
	}
	var queue, infer time.Duration
	var inferenceStart time.Time
	category := "security." + call.Stage
	if call.Stage == "user_authorization" || call.Stage == "website_authorization" {
		category = "approval." + call.Stage
	}
	defer func() {
		record := llm.Call{Provider: s.ProviderID, Model: s.cfg.Model, Category: category, Duration: infer, Usage: usage.Reported(err), Failed: err != nil}
		if s.log != nil {
			level := slog.LevelInfo
			if err != nil {
				level = slog.LevelError
			}
			scope := security.Identity(ctx)
			log := s.log
			if !inferenceStart.IsZero() {
				log = log.With(record.LogFields()...)
			}
			log.Log(ctx, level, "security service call", "work_id", scope.WorkID, "session_id", scope.SessionID, "call_id", scope.CallID, "service", s.name, "protocol", s.cfg.Protocol, "provider", s.cfg.BaseURL, "requested_model", s.cfg.Model, "stage", call.Stage, "queue_ms", queue.Milliseconds(), "inference_ms", infer.Milliseconds(), "duration_ms", time.Since(started).Milliseconds(), "error_kind", errorKind(err))
		}
		if !inferenceStart.IsZero() && s.Observer != nil {
			s.Observer(record)
		}
	}()
	select {
	case s.admission <- struct{}{}:
		defer func() { <-s.admission }()
	default:
		return &security.Error{Purpose: call.Stage, Reason: "queue_full"}
	}
	wait, cancel := context.WithTimeout(ctx, call.QueueTimeout)
	if !progress.Acquire(wait, s.slots, "security_concurrency") {
		cancel()
		queue = time.Since(started)
		return &security.Error{Purpose: call.Stage, Reason: "queue_timeout", Cause: wait.Err()}
	}
	defer func() { <-s.slots }()
	cancel()
	queue = time.Since(started)
	run, stop := context.WithTimeout(ctx, call.InferenceTimeout)
	defer stop()
	inferenceStart = time.Now()
	err = fn(run)
	infer = time.Since(inferenceStart)
	if run.Err() != nil {
		return &security.Error{Purpose: call.Stage, Reason: "inference_timeout", Cause: run.Err()}
	}
	return err
}
func (s *Service) Complete(ctx context.Context, r llm.Request, sink llm.StreamSink) (result llm.Response, err error) {
	if s.generator == nil {
		return result, errors.New("service does not support generation")
	}
	r.Model = s.cfg.Model
	r.Thinking = s.cfg.Thinking
	err = s.invoke(ctx, &result.Usage, func(c context.Context) error {
		var e error
		result, e = s.generator.Complete(c, r, sink)
		if s.log != nil && result.Model != "" && len(result.Model) < 256 {
			s.log.InfoContext(c, "security provider response", "service", s.name, "returned_model", result.Model)
		}
		return e
	})
	return
}

// DecisionAdapter intentionally exposes classification only for a decision driver.
type DecisionAdapter struct{ *Service }

func (s DecisionAdapter) Decide(ctx context.Context, policy, input string, options []security.DecisionOption) (result security.DecisionResult, err error) {
	var usage llm.Usage
	err = s.invoke(ctx, &usage, func(c context.Context) error {
		stage := security.CurrentReviewCall(c).Stage
		// encoding/json sorts the criteria keys. Keep null for bare labels.
		criteria := make(map[string]*string, len(options))
		for _, option := range options {
			var description *string
			if option.Description != "" {
				description = &option.Description
			}
			criteria[option.Label] = description
		}
		raw, _ := json.Marshal(map[string]any{"model": s.cfg.Model, "state": input, "questions": map[string]any{"review": map[string]any{"type": "choice", "instructions": policy, "criteria": criteria}}})
		base := strings.TrimRight(s.cfg.BaseURL, "/")
		if !strings.HasSuffix(base, "/v1") {
			base += "/v1"
		}
		req, e := http.NewRequestWithContext(c, "POST", base+"/systemone", bytes.NewReader(raw))
		if e != nil {
			return errors.New("invalid decision endpoint")
		}
		req.Header.Set("Content-Type", "application/json")
		if s.cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)
		}
		client := http.Client{Transport: s.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, e := client.Do(req)
		if e != nil {
			reason := "connection_failed"
			if errors.Is(e, syscall.ECONNREFUSED) {
				reason = "connection_refused"
			}
			return &security.Error{Purpose: stage, Reason: reason}
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return &security.Error{Purpose: stage, Reason: fmt.Sprintf("http_%d", resp.StatusCode)}
		}
		body, e := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if e != nil || len(body) > 65536 {
			return &security.Error{Purpose: stage, Reason: "invalid_response_size"}
		}
		var response struct {
			Usage   json.RawMessage `json:"usage"`
			Model   string          `json:"model"`
			Answers map[string]struct {
				Type          string              `json:"type"`
				Choice        string              `json:"choice"`
				Probabilities map[string]*float64 `json:"probabilities"`
			} `json:"answers"`
		}
		invalid := &security.Error{Purpose: stage, Reason: "invalid_decision"}
		if err := json.Unmarshal(body, &response); err != nil {
			return invalid
		}
		if s.DecodeUsage != nil {
			usage = s.DecodeUsage(response.Usage)
		}
		if response.Model != s.cfg.Model {
			return &security.Error{Purpose: stage, Reason: "model_mismatch"}
		}
		a, ok := response.Answers["review"]
		if !ok || a.Type != "choice" {
			return invalid
		}
		probs := make(map[string]float64, len(a.Probabilities))
		for label, p := range a.Probabilities {
			if p == nil {
				return invalid
			}
			probs[label] = *p
		}
		result = security.DecisionResult{Answer: a.Choice, Probabilities: probs}
		if err := ValidateDecision(result, options); err != nil {
			return invalid
		}
		if s.log != nil {
			s.log.InfoContext(c, "security provider response", "service", s.name, "returned_model", response.Model)
		}
		return nil
	})
	return
}
func ValidateDecision(r security.DecisionResult, options []security.DecisionOption) error {
	if len(r.Probabilities) != len(options) {
		return errors.New("incomplete decision distribution")
	}
	total, best := 0.0, -1.0
	answer := ""
	for _, option := range options {
		l := option.Label
		p, ok := r.Probabilities[l]
		if !ok || math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			return errors.New("invalid decision probability")
		}
		total += p
		if p > best {
			best = p
			answer = l
		}
	}
	if math.Abs(total-1) > .001 || r.Answer != answer {
		return errors.New("invalid decision distribution")
	}
	return nil
}
func errorKind(err error) string {
	if err == nil {
		return ""
	}
	var e *security.Error
	if errors.As(err, &e) {
		return e.Reason
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "provider_failed"
}
