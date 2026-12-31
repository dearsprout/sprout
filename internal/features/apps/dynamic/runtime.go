package dynamic

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/quickjs"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

//go:embed execute.js
var driver string

// The Mac can run a app operation without launching a browser or a separate
// process. One worker at a time bounds aggregate WebAssembly memory.
var runtimeSlot = make(chan struct{}, 1)

type outcome struct {
	dynamicdata.Definition
	Data               json.RawMessage          `json:"data"`
	State              json.RawMessage          `json:"state"`
	InvalidatedQueries []string                 `json:"invalidatedQueries"`
	Missing            bool                     `json:"missing"`
	Calls              []dynamicdata.Request    `json:"calls"`
	Waiting            bool                     `json:"waiting"`
	Task               *dynamicdata.TaskRequest `json:"-"`
}

type execution struct {
	Kind    string            `json:"kind"`
	Name    string            `json:"name"`
	ID      string            `json:"id"`
	Args    json.RawMessage   `json:"args"`
	State   json.RawMessage   `json:"state"`
	Now     time.Time         `json:"now"`
	Answers []json.RawMessage `json:"answers,omitempty"`
}

func Inspect(ctx context.Context, program string) (dynamicdata.Definition, error) {
	result, err := execute(ctx, program, execution{Kind: "inspect"})
	if err != nil {
		return dynamicdata.Definition{}, err
	}
	if len(result.Actions) > dynamicdata.MaxCommands || len(result.Queries) > dynamicdata.MaxCommands || len(result.Queries) == 0 {
		return dynamicdata.Definition{}, dynamicdata.ErrOperationFailed
	}
	for _, names := range [][]string{result.Actions, result.Queries} {
		for _, name := range names {
			if !dynamicdata.NamePattern.MatchString(name) {
				return dynamicdata.Definition{}, dynamicdata.ErrOperationFailed
			}
		}
	}
	return result.Definition, nil
}

// Run evaluates local examples only. Published operations supply a bound host to Evaluate.
func Run(ctx context.Context, program string, definition dynamicdata.Definition, call dynamicdata.Call, current json.RawMessage, action bool, now time.Time) (dynamicdata.Result, error) {
	return Evaluate(ctx, program, definition, call, current, action, now, dynamicdata.Execution{Invoke: Sample})
}

func Evaluate(ctx context.Context, program string, definition dynamicdata.Definition, call dynamicdata.Call, current json.RawMessage, action bool, now time.Time, exec dynamicdata.Execution) (dynamicdata.Result, error) {
	if err := call.Normalize(action); err != nil {
		return dynamicdata.Result{}, err
	}
	kind, names := "query", definition.Queries
	if action {
		kind, names = "action", definition.Actions
	}
	if !slices.Contains(names, call.Name) {
		return dynamicdata.Result{}, dynamicdata.ErrOperationMissing
	}
	result, err := replay(ctx, program, definition, execution{Kind: kind, Name: call.Name, ID: call.ID, Args: call.Args, State: current, Now: now.UTC()}, exec)
	if err != nil {
		return dynamicdata.Result{}, err
	}
	if result.Missing || len(result.Data) == 0 || len(result.Data) > dynamicdata.MaxResult {
		return dynamicdata.Result{}, dynamicdata.ErrOperationFailed
	}
	if action {
		if !dynamicdata.ValidObject(result.State, dynamicdata.MaxState) || len(result.InvalidatedQueries) > dynamicdata.MaxCommands {
			return dynamicdata.Result{}, dynamicdata.ErrOperationFailed
		}
		for _, name := range result.InvalidatedQueries {
			if !slices.Contains(definition.Queries, name) {
				return dynamicdata.Result{}, dynamicdata.ErrOperationFailed
			}
		}
		queries := result.InvalidatedQueries
		if len(queries) == 0 {
			queries = definition.Queries
		}
		sorted := slices.Clone(queries)
		slices.Sort(sorted)
		return dynamicdata.Result{Data: result.Data, State: result.State, InvalidatedQueries: slices.Compact(sorted), Task: result.Task}, nil
	}
	expanded, err := expandImages(ctx, result.Data, exec.ReadImage)
	return dynamicdata.Result{Data: expanded}, err
}

func execute(ctx context.Context, program string, input execution) (outcome, error) {
	if program == "" || len(program) > dynamicdata.MaxProgram {
		return outcome{}, dynamicdata.ErrOperationFailed
	}
	envelope, err := json.Marshal(input)
	if err != nil {
		return outcome{}, errors.Join(dynamicdata.ErrOperationFailed, err)
	}
	quotedEnvelope, _ := json.Marshal(string(envelope))
	quotedProgram, _ := json.Marshal("\"use strict\";\n" + program)
	script := driver + "(JSON.parse(" + string(quotedEnvelope) + ")," + string(quotedProgram) + ")"
	var raw []byte
	err = withWorker(ctx, func(ctx context.Context, w *quickjs.Worker) error {
		var err error
		raw, err = w.Eval(ctx, script, 0, dynamicdata.MaxResult+dynamicdata.MaxState+(16<<10), nil)
		if err != nil {
			return errors.Join(dynamicdata.ErrOperationFailed, err)
		}
		return nil
	})
	if err != nil {
		return outcome{}, err
	}
	var result outcome
	if err := json.Unmarshal(raw, &result); err != nil {
		return outcome{}, errors.Join(dynamicdata.ErrOperationFailed, err)
	}
	return result, nil
}

func withWorker(ctx context.Context, run func(context.Context, *quickjs.Worker) error) error {
	worker, err := quickjs.Compile()
	if err != nil {
		return errors.Join(dynamicdata.ErrOperationFailed, err)
	}
	admission, cancelAdmission := context.WithTimeout(ctx, 2*time.Second)
	defer cancelAdmission()
	select {
	case runtimeSlot <- struct{}{}:
		defer func() { <-runtimeSlot }()
	case <-admission.Done():
		return dynamicdata.ErrRuntimeBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 450*time.Millisecond)
	defer cancel()

	return run(ctx, worker)
}
