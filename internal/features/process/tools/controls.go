package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type Tools struct {
	*assistantdata.Registration
	ProcessControls ProcessControls
	Store           any
}

// ProcessControls delegates to the same lease-checked coordinator for launch and control.
type ProcessControls interface {
	ExecModel(context.Context, workdata.Work, rttool.Call) (string, error)
	ControlModel(context.Context, workdata.Work, rttool.Call) (string, error)
}

//go:embed schemas/process.json
var processSchemas []byte

type processSchema struct {
	Mode       tooldata.Mode
	Seconds    int
	Name       string `json:"name"`
	Prompt     string `json:"prompt"`
	Parameters struct {
		Type       string                    `json:"type"`
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	} `json:"parameters"`
}

func (r *Tools) RegisterProcessControls() {
	if r.ProcessControls == nil {
		return
	}
	r.registerExec()
	var specs []processSchema
	if json.Unmarshal(processSchemas, &specs) != nil {
		panic("invalid compiled process schemas")
	}
	for _, spec := range specs {
		needed := map[string]bool{}
		for _, n := range spec.Parameters.Required {
			needed[n] = true
		}
		names := make([]string, 0, len(spec.Parameters.Properties))
		for n := range spec.Parameters.Properties {
			names = append(names, n)
		}
		sort.Strings(names)
		fields := make([]rttool.Field, 0, len(names))
		for _, n := range names {
			property := spec.Parameters.Properties[n]
			kind, _ := property["type"].(string)
			if kind == "array" {
				kind = "string_array"
			}
			fields = append(fields, rttool.Field{Name: n, Kind: kind, Required: needed[n], Literal: n == "data", Schema: property})
		}
		name := spec.Name

		r.Add(name, spec.Prompt, tooldata.Use(spec.Mode, tooldata.UserCommand, tooldata.Deferred, time.Duration(spec.Seconds)*time.Second, tooldata.Show(tooldata.Plain, "使用工具 "+name, tooldata.Generic, tooldata.NoActivity)), fields, func(ctx context.Context, w assistantdata.Invocation, _ rttool.Arguments) (any, error) {
			reply, err := r.ProcessControls.ControlModel(ctx, w.Work, w.Call)
			return assistantdata.TextResult(reply), processControlError(err)
		})
		e := r.Entries.Get(name)
		e.Allowed = workdata.Work.CanExecuteCommand
		var params map[string]any
		if err := json.Unmarshal(e.Spec.Parameters, &params); err != nil {
			panic(err)
		}
		params["required"] = spec.Parameters.Required
		e.Spec.Parameters = llm.Schema(params)
		r.Entries.Set(name, e)
	}
}

func processControlError(err error) error {
	switch {
	case errors.Is(err, execcontract.ErrOutcomeUnknown):
		return err
	case errors.Is(err, execcontract.ErrNotFound):
		return rttool.InputError("unknown process session")
	case errors.Is(err, execcontract.ErrConflict):
		return rttool.InputError("process action conflicts with its earlier request")
	case errors.Is(err, execcontract.ErrInvalid):
		return rttool.InputError("invalid process control arguments or state")
	case errors.Is(err, execcontract.ErrCompletionQueued):
		return rttool.InputError("the terminal result is queued for automatic delivery; do not poll or rerun it")
	case errors.Is(err, execcontract.ErrInputClosed):
		return rttool.InputError("process stdin is closed or the process has exited")
	case errors.Is(err, execcontract.ErrRunning):
		return rttool.InputError("the process is still running; stop it before clearing")
	case errors.Is(err, execcontract.ErrBusy):
		return rttool.InputError("process control capacity is exhausted; inspect existing state")
	case errors.Is(err, execcontract.ErrUnavailable):
		return rttool.InputError("the isolated process host is unavailable")
	}
	return err
}

func processControlWork(work workdata.Work) bool {
	return work.InteractiveChat()
}
