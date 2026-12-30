package dynamic

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

//go:embed execute.js
var driver string

//go:embed quickjs.wasm
var quickJS []byte

var compileWorker = sync.OnceValues(func() (*worker, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	vm := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithMemoryLimitPages(384).WithCloseOnContextDone(true))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, vm); err != nil {
		_ = vm.Close(context.Background())
		return nil, err
	}
	// The module declares the import for its C bridge, but Sprout installs no
	// callable Go functions in the JavaScript context.
	if _, err := vm.NewHostModuleBuilder("env").NewFunctionBuilder().
		WithFunc(func(uint32, uint64, uint32, uint32) uint64 {
			panic("app programs cannot call host function proxies")
		}).Export("jsFunctionProxy").Instantiate(ctx); err != nil {
		_ = vm.Close(context.Background())
		return nil, err
	}
	module, err := vm.CompileModule(ctx, quickJS)
	if err != nil {
		_ = vm.Close(context.Background())
		return nil, err
	}
	return &worker{runtime: vm, module: module}, nil
})

// The Mac can run a app operation without launching a browser or a separate
// process. One worker at a time bounds aggregate WebAssembly memory.
var runtimeSlot = make(chan struct{}, 1)

type worker struct {
	runtime wazero.Runtime
	module  wazero.CompiledModule
}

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
	err = withWorker(ctx, func(ctx context.Context, w *worker) error {
		var err error
		raw, err = w.eval(ctx, script, 0)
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

func withWorker(ctx context.Context, run func(context.Context, *worker) error) error {
	worker, err := compileWorker()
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

func (w *worker) eval(ctx context.Context, source string, flags uint64) ([]byte, error) {
	// The default module configuration has no preopened directories,
	// environment, or inherited standard streams.
	module, err := w.runtime.InstantiateModule(ctx, w.module, wazero.NewModuleConfig().
		WithName("").WithStartFunctions().WithSysWalltime().WithSysNanotime())
	if err != nil {
		return nil, err
	}
	defer func() { _ = module.Close(context.Background()) }()
	memory := module.Memory()
	js, err := wasmValue(ctx, module, "New_QJS", 16<<20, 256<<10, 0, 0)
	if err != nil || js == 0 {
		return nil, errors.Join(errors.New("create guest JavaScript runtime"), err)
	}
	jsContext, err := wasmValue(ctx, module, "QJS_GetContext", js)
	if err != nil || jsContext == 0 {
		return nil, errors.Join(errors.New("create guest JavaScript context"), err)
	}
	program, err := wasmValue(ctx, module, "malloc", uint64(len(source))+1)
	if err != nil || program == 0 || !memory.Write(uint32(program), append([]byte(source), 0)) {
		return nil, errors.Join(errors.New("copy guest script"), err)
	}
	option, err := wasmValue(ctx, module, "QJS_CreateEvalOption", program, 0, 0, 0, flags)
	if err != nil || option == 0 {
		return nil, errors.Join(errors.New("initialize guest script"), err)
	}
	value, err := wasmValue(ctx, module, "QJS_Eval", jsContext, option)
	if err != nil {
		return nil, err
	}
	if flags&jsCompileOnly != 0 {
		return nil, compilationError(ctx, module, jsContext, source, flags)
	}
	promise, err := wasmValue(ctx, module, "QJS_IsPromise", jsContext, value)
	if err != nil {
		return nil, err
	}
	if promise != 0 {
		value, err = wasmValue(ctx, module, "js_std_await", jsContext, value)
		if err != nil {
			return nil, err
		}
	}
	isString, err := wasmValue(ctx, module, "QJS_IsString", value)
	if err != nil || isString == 0 {
		return nil, errors.Join(errors.New("guest did not produce JSON"), err)
	}
	return guestString(ctx, module, jsContext, value)
}

func guestString(ctx context.Context, module api.Module, jsContext, value uint64) ([]byte, error) {
	memory := module.Memory()
	descriptor, err := wasmValue(ctx, module, "QJS_ToCString", jsContext, value)
	if err != nil || descriptor == 0 {
		return nil, errors.Join(errors.New("read guest result"), err)
	}
	packed, ok := memory.ReadUint64Le(uint32(descriptor))
	length := uint32(packed)
	if !ok || length > dynamicdata.MaxResult+dynamicdata.MaxState+(16<<10) {
		return nil, errors.New("guest result exceeds limit")
	}
	raw, ok := memory.Read(uint32(packed>>32), length)
	if !ok {
		return nil, errors.New("guest result is outside memory")
	}
	return slices.Clone(raw), nil
}

func wasmValue(ctx context.Context, module api.Module, name string, args ...uint64) (uint64, error) {
	function := module.ExportedFunction(name)
	if function == nil {
		return 0, fmt.Errorf("missing guest export %s", name)
	}
	values, err := function.Call(ctx, args...)
	if err != nil {
		return 0, err
	}
	return values[0], nil
}
