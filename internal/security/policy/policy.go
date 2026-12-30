// Package policy applies product security policies using the configured model.
// A classification never grants host capabilities or replaces authorization.
package policy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type Service struct {
	budget         *contract.ReviewConfig
	cacheNamespace string
	model          contract.Model
	slots          chan struct{}
	prompts        contract.Policies
}

// New receives the raw provider, never GuardedModel (which would recurse).
func New(next contract.Model, prompts contract.Policies) *Service {
	return &Service{cacheNamespace: rand.Text(), model: next, prompts: prompts, slots: make(chan struct{}, 2)}
}
func (s *Service) context(ctx context.Context) (context.Context, error) {
	if s.prompts == nil {
		return ctx, &contract.Error{Purpose: "policy", Reason: "unavailable"}
	}
	return s.prompts.Capture(ctx)
}

const maxReviewBytes = 512 << 10

func reviewInputLimit(stage string) int {
	// The command can appear both verbatim and in path hints, escaped
	// inside operation JSON and again in the conversation envelope.
	if stage == userStage {
		return 1 << 20
	}
	return maxReviewBytes
}

// infer enforces a separate tool-free call. No scores are fabricated from a
// generated label. Queue wait and inference share the deadline; failures aren't cached.
func (s *Service) infer(ctx context.Context, stage, system, input string) (out string, failure error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	started := time.Now()
	hit := false
	queued := time.Duration(0)
	digest := sha256.Sum256([]byte(system))
	defer func() {
		if trace, ok := ctx.Value(traceKey{}).(*[]contract.PolicyResult); ok && failure == nil {
			*trace = append(*trace, contract.PolicyResult{Stage: stage, PolicySHA256: hex.EncodeToString(digest[:]), Raw: out, Duration: time.Since(started), CacheHit: hit})
		}
		telemetry.Logger(ctx).InfoContext(ctx, "security model check", "stage", stage, "duration_ms", time.Since(started).Milliseconds(), "queue_ms", queued.Milliseconds(), "cache_hit", hit, "policy_sha256", hex.EncodeToString(digest[:]), "input_bytes", len(input), "error_kind", failureCode(failure))
	}()
	if strings.TrimSpace(system) == "" {
		return "", &contract.Error{Purpose: stage, Reason: "invalid_policy"}
	}
	if s.model == nil {
		return "", &contract.Error{Purpose: stage, Reason: "unavailable"}
	}
	// Do not silently truncate a security decision's evidence.
	if len(input) > reviewInputLimit(stage) {
		return "", &contract.Error{Purpose: stage, Reason: "input_budget_exceeded"}
	}
	scope, _ := json.Marshal(contract.Identity(ctx))
	key := sha256.Sum256([]byte(string(scope) + "\x00" + s.cacheNamespace + "\x00" + stage + "\x00" + system + "\x00" + input))
	c := contract.CacheFrom(ctx)
	if c != nil {
		out, hit = c.Get(key)
		if hit {
			return out, nil
		}
	}
	parent := ctx
	if s.budget != nil {
		ctx = contract.WithReviewCall(ctx, contract.ReviewCall{Stage: stage, QueueTimeout: s.budget.QueueTimeout, InferenceTimeout: s.budget.InferenceTimeout})
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if !progress.Acquire(ctx, s.slots, "review_concurrency") {
			return "", &contract.Error{Purpose: stage, Reason: "timeout", Cause: ctx.Err()}
		}
		defer func() { <-s.slots }()
		queued = time.Since(started)
	}
	request := llm.Request{System: system, Messages: runagent.Messages([]runagent.Item{runagent.Text("user", input)}), ToolChoice: llm.ToolChoice{Mode: "none"}}
	if stage == userStage {
		request.Temperature = new(float64)
		request.JSONMode = true
		request.Thinking = llm.ThinkingDisabled
		request.MaxOutputTokens = 64
		request.ToolChoice = llm.ToolChoice{}
	}
	reply, err := s.model.Complete(ctx, request, nil)
	if err != nil {
		if parent.Err() != nil {
			return "", parent.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", &contract.Error{Purpose: stage, Reason: "timeout"}
		}
		var failure *contract.Error
		if errors.As(err, &failure) {
			return "", err
		}
		return "", &contract.Error{Purpose: stage, Reason: "provider_failed", Cause: err}
	}
	if stage == userStage && (reply.StopReason != "end_turn" || reply.Message.Reasoning() != "" || s.budget != nil && s.budget.Model != "" && reply.Model != s.budget.Model) {
		return "", &contract.Error{Purpose: stage, Reason: "invalid_response"}
	}
	if len(reply.Message.Calls()) > 0 {
		return "", &contract.Error{Purpose: stage, Reason: "unexpected_tool_call"}
	}
	out = strings.TrimSpace(reply.Message.Text())
	if out == "" {
		return "", invalidResult(stage, stage, "$", "empty_output", out)
	}
	if len(out) > 128<<10 {
		return "", invalidResult(stage, stage, "$", "output_budget_exceeded", out)
	}
	// Cache raw completed output; each use still validates its protocol.
	if c != nil {
		c.Put(key, out)
	}
	return out, nil
}

func (s *Service) String() string { return "security checks through configured model provider" }

// strictJSON accepts a single JSON value and refuses duplicate object keys.
func strictJSON(raw string, target any) error {
	if !json.Valid([]byte(raw)) {
		return errors.New("invalid JSON")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	var walk func() error
	walk = func() error {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := token.(json.Delim); ok {
			switch d {
			case '{':
				seen := map[string]bool{}
				for dec.More() {
					k, e := dec.Token()
					if e != nil {
						return e
					}
					key, ok := k.(string)
					if !ok || seen[key] {
						return errors.New("duplicate key")
					}
					seen[key] = true
					if e = walk(); e != nil {
						return e
					}
				}
			case '[':
				for dec.More() {
					if err = walk(); err != nil {
						return err
					}
				}
			default:
				return errors.New("invalid delimiter")
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	if err := walk(); err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}
