package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type dynamicAppTaskStore interface {
	DynamicAppTaskMessage(context.Context, workdata.Work) (string, error)
	CompleteDynamicAppTask(context.Context, workdata.Work, json.RawMessage) error
	FailDynamicAppTask(context.Context, workdata.Work, string) error
}

func Blueprint(ctx context.Context, r *assistantdata.Role) error {
	store, ok := r.Store.(dynamicAppTaskStore)
	if !ok {
		return recorderr.ErrInvalid
	}
	work := r.Work
	r.Agent.Tools = []string{"browser.search", "browser.open"}
	if err := r.DeclareTools(ctx, false); err != nil {
		return err
	}
	r.Static(promptdata.Resolve(ctx, "app/task"))
	r.Agent.Budget.MaxSteps = 8
	r.OnFailure(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		code := dynamicAppTaskFailureCode(e.Failure)
		if code == "" {
			code = "app_task_model_failed"
		}
		return hook.Decision{}, store.FailDynamicAppTask(ctx, work, code)
	})
	message, err := store.DynamicAppTaskMessage(ctx, work)
	if err != nil {
		return err
	}
	r.Input.Input = []runagent.Item{runagent.Text("user", message)}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		return hook.Decision{}, deliver(ctx, store, work, e.Text)
	})
	return nil
}
func deliver(ctx context.Context, store dynamicAppTaskStore, work workdata.Work, raw string) error {
	if len(raw) > dynamicdata.MaxArgs+1024 {
		return store.FailDynamicAppTask(ctx, work, "app_task_result_invalid")
	}
	args, err := dynamicAppTaskArguments(raw)
	if err != nil {
		return store.FailDynamicAppTask(ctx, work, "app_task_result_invalid")
	}
	if err := store.CompleteDynamicAppTask(ctx, work, args); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if code := dynamicAppTaskFailureCode(err); code != "" {
			return store.FailDynamicAppTask(ctx, work, code)
		}
		if work.Failures >= 3 && !errors.Is(err, job.ErrLease) {
			return store.FailDynamicAppTask(ctx, work, "app_task_callback_failed")
		}
		return err
	}
	return nil
}

func dynamicAppTaskArguments(text string) (json.RawMessage, error) {
	var output struct {
		Args json.RawMessage `json:"args"`
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") && strings.HasSuffix(text, "```") {
		_, text, _ = strings.Cut(text, "\n")
		text = strings.TrimSpace(strings.TrimSuffix(text, "```"))
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&output) != nil {
		return nil, recorderr.ErrInvalid
	}
	var extra json.RawMessage
	if decoder.Decode(&extra) != io.EOF {
		return nil, recorderr.ErrInvalid
	}
	args := bytes.TrimSpace(output.Args)
	if len(args) == 0 || args[0] != '{' || len(args) > dynamicdata.MaxArgs {
		return nil, recorderr.ErrInvalid
	}
	return args, nil
}

func dynamicAppTaskFailureCode(err error) string {
	switch {
	case errors.Is(err, dynamicdata.ErrPublicationChanged):
		return "publication_changed"
	case errors.Is(err, dynamicdata.ErrTaskExpired):
		return "app_task_expired"
	case errors.Is(err, recorderr.ErrNotFound):
		return "app_unavailable"
	case errors.Is(err, recorderr.ErrInvalid), errors.Is(err, dynamicdata.ErrTaskForbidden),
		errors.Is(err, dynamicdata.ErrOperationFailed), errors.Is(err, dynamicdata.ErrOperationMissing),
		errors.Is(err, dynamicdata.ErrActionIDConflict):
		return "app_task_callback_failed"
	default:
		return ""
	}
}
