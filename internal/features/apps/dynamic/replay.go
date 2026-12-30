package dynamic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"

	d "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

const maxCapabilityBytes = 48 << 10

// This limiter belongs only to app actions. Chat has its own budgets.
var slots = make(chan struct{}, 4)

func validateRequest(req d.Request, grant d.Capability, exec d.Execution) (d.Options, error) {
	var opts d.Options
	if !slices.Contains(grant.Uses, req.Kind) {
		if req.Kind == "task" {
			return opts, d.ErrTaskForbidden
		}
		return opts, d.ErrCapabilityForbidden
	}
	if strings.TrimSpace(req.Value) == "" || len(req.Value) > 8192 || len(req.Options) > maxCapabilityBytes || !d.ValidObject(req.Options, maxCapabilityBytes) || json.Unmarshal(req.Options, &opts) != nil {
		return opts, d.ErrOperationFailed
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.Options, &fields) != nil {
		return opts, d.ErrOperationFailed
	}
	keys := map[string][]string{"search": {"limit"}, "fetch": {}, "image": {"referenceImages"}, "inference": {"prompt", "input", "schema", "images"}, "task": {"expectsAction"}}
	for k, v := range fields {
		if !slices.Contains(keys[req.Kind], k) || k != "input" && string(v) == "null" {
			return opts, d.ErrOperationFailed
		}
	}
	for _, ids := range [][]string{opts.Images, opts.ReferenceImages} {
		for _, id := range ids {
			if !imageID.MatchString(id) {
				return opts, d.ErrOperationFailed
			}
		}
	}
	switch req.Kind {
	case "task":
		if exec.Scheduled || exec.Callback || grant.ExpectsAction == "" || opts.ExpectsAction != grant.ExpectsAction {
			return opts, d.ErrTaskForbidden
		}
		if _, err := (d.TaskRequest{Message: req.Value, ExpectsAction: opts.ExpectsAction}).Normalize(); err != nil {
			return opts, d.ErrOperationFailed
		}
	case "search":
		if len(req.Value) > 2048 || fields["limit"] != nil && (opts.Limit < 1 || opts.Limit > 10) {
			return opts, d.ErrOperationFailed
		}
	case "fetch":
		address, err := url.Parse(req.Value)
		if len(req.Value) > 4096 || err != nil || address.Hostname() == "" || (address.Scheme != "https" && address.Scheme != "http") {
			return opts, d.ErrOperationFailed
		}
	case "image":
		if len(opts.ReferenceImages) > 3 || len(req.Value) > 8000 {
			return opts, d.ErrOperationFailed
		}
	case "inference":
		if len(req.Value) > 256 || len(opts.Images) > 3 || strings.TrimSpace(opts.Prompt) == "" || len(opts.Prompt) > 8192 || !d.ValidObject(opts.Schema, 8192) {
			return opts, d.ErrOperationFailed
		}
		if _, err := schemaFor(opts.Schema); err != nil {
			return opts, err
		}
	}
	return opts, nil
}

func replay(ctx context.Context, program string, def d.Definition, in execution, exec d.Execution) (outcome, error) {
	grant := def.Grant(in.Name)
	var prior []d.Request
	var task *d.TaskRequest
	limits := map[string]int{"inference": 6, "search": 6, "fetch": 6, "image": 2, "task": 1}
	for {
		result, err := execute(ctx, program, in)
		if err != nil {
			return outcome{}, err
		}
		if len(result.Calls) < len(prior) {
			return outcome{}, d.ErrStateChanged
		}
		for i, req := range prior {
			actual := result.Calls[i]
			if req.Kind != actual.Kind || req.Value != actual.Value || !bytes.Equal(req.Options, actual.Options) {
				return outcome{}, d.ErrStateChanged
			}
		}
		if !result.Waiting {
			if len(result.Calls) != len(prior) {
				return outcome{}, d.ErrOperationFailed
			}
			result.Task = task
			return result, nil
		}
		if in.Kind != "action" || len(result.Calls) == len(prior) || exec.Invoke == nil {
			return outcome{}, d.ErrOperationFailed
		}
		start := len(prior)
		for _, req := range result.Calls[start:] {
			opts, err := validateRequest(req, grant, exec)
			if err != nil {
				return outcome{}, err
			}
			limits[req.Kind]--
			if limits[req.Kind] < 0 {
				return outcome{}, d.ErrOperationFailed
			}
			if req.Kind == "task" {
				task = &d.TaskRequest{Message: req.Value, ExpectsAction: opts.ExpectsAction}
			}
		}
		prior = result.Calls
		answers := make([]json.RawMessage, len(prior))
		copy(answers, in.Answers)
		errs := make([]error, len(prior))
		var wg sync.WaitGroup
		for i := start; i < len(prior); i++ {
			wg.Go(func() {
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				case <-ctx.Done():
					errs[i] = ctx.Err()
					return
				}
				answers[i], errs[i] = exec.Invoke(ctx, i, prior[i])
			})
		}
		wg.Wait()
		for i := start; i < len(prior); i++ {
			if errs[i] != nil {
				return outcome{}, errs[i]
			}
			var reply struct{ Status, TaskID string }
			if len(answers[i]) > maxCapabilityBytes || json.Unmarshal(answers[i], &reply) != nil || reply.Status != "ready" && reply.Status != "failed" {
				return outcome{}, d.ErrOperationFailed
			}
			if exec.Scheduled && reply.Status == "failed" {
				return outcome{}, d.ErrSourceFailed
			}
			if prior[i].Kind == "task" {
				if reply.Status == "failed" {
					task = nil
				} else if reply.TaskID == "" {
					return outcome{}, d.ErrOperationFailed
				} else {
					task.ID = reply.TaskID
				}
			}
		}
		in.Answers = answers
	}
}

func Sample(_ context.Context, _ int, r d.Request) (json.RawMessage, error) {
	switch r.Kind {
	case "search":
		return json.RawMessage(`{"status":"ready","results":[{"title":"示例","url":"https://example.org/","snippet":"示例内容"}],"observedAt":"2026-01-01T00:00:00Z"}`), nil
	case "fetch":
		return json.RawMessage(`{"status":"ready","title":"示例","url":"https://example.org/","text":"示例内容","observedAt":"2026-01-01T00:00:00Z"}`), nil
	case "image":
		return json.RawMessage(`{"status":"ready","imageId":"00000000000000000000000000000001"}`), nil
	case "inference":
		return json.RawMessage(`{"status":"ready","data":{}}`), nil
	case "task":
		return json.RawMessage(`{"status":"ready","taskId":"00000000000000000000000000000002"}`), nil
	}
	return nil, errors.New("unknown capability")
}
