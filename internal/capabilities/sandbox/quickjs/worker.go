package quickjs

import (
	"context"
	_ "embed"

	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

//go:embed quickjs.wasm
var quickJS []byte

var Compile = sync.OnceValues(func() (*Worker, error) {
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
	return &Worker{runtime: vm, module: module}, nil
})

type Worker struct {
	runtime wazero.Runtime
	module  wazero.CompiledModule
}

func (w *Worker) Eval(ctx context.Context, source string, flags uint64, limit uint32, check func(context.Context, api.Module, uint64, string, uint64) error) ([]byte, error) {
	// The default module configuration has no preopened directories,
	// environment, or inherited standard streams.
	module, err := w.runtime.InstantiateModule(ctx, w.module, wazero.NewModuleConfig().
		WithName("").WithStartFunctions().WithSysWalltime().WithSysNanotime())
	if err != nil {
		return nil, err
	}
	defer func() { _ = module.Close(context.Background()) }()
	memory := module.Memory()
	js, err := Value(ctx, module, "New_QJS", 16<<20, 256<<10, 0, 0)
	if err != nil || js == 0 {
		return nil, errors.Join(errors.New("create guest JavaScript runtime"), err)
	}
	jsContext, err := Value(ctx, module, "QJS_GetContext", js)
	if err != nil || jsContext == 0 {
		return nil, errors.Join(errors.New("create guest JavaScript context"), err)
	}
	program, err := Value(ctx, module, "malloc", uint64(len(source))+1)
	if err != nil || program == 0 || !memory.Write(uint32(program), append([]byte(source), 0)) {
		return nil, errors.Join(errors.New("copy guest script"), err)
	}
	option, err := Value(ctx, module, "QJS_CreateEvalOption", program, 0, 0, 0, flags)
	if err != nil || option == 0 {
		return nil, errors.Join(errors.New("initialize guest script"), err)
	}
	value, err := Value(ctx, module, "QJS_Eval", jsContext, option)
	if err != nil {
		return nil, err
	}
	if check != nil {
		return nil, check(ctx, module, jsContext, source, flags)
	}
	promise, err := Value(ctx, module, "QJS_IsPromise", jsContext, value)
	if err != nil {
		return nil, err
	}
	if promise != 0 {
		value, err = Value(ctx, module, "js_std_await", jsContext, value)
		if err != nil {
			return nil, err
		}
	}
	isString, err := Value(ctx, module, "QJS_IsString", value)
	if err != nil || isString == 0 {
		return nil, errors.Join(errors.New("guest did not produce JSON"), err)
	}
	return GuestString(ctx, module, jsContext, value, limit)
}

func GuestString(ctx context.Context, module api.Module, jsContext, value uint64, limit uint32) ([]byte, error) {
	memory := module.Memory()
	descriptor, err := Value(ctx, module, "QJS_ToCString", jsContext, value)
	if err != nil || descriptor == 0 {
		return nil, errors.Join(errors.New("read guest result"), err)
	}
	packed, ok := memory.ReadUint64Le(uint32(descriptor))
	length := uint32(packed)
	if !ok || length > limit {
		return nil, errors.New("guest result exceeds limit")
	}
	raw, ok := memory.Read(uint32(packed>>32), length)
	if !ok {
		return nil, errors.New("guest result is outside memory")
	}
	return slices.Clone(raw), nil
}

func Value(ctx context.Context, module api.Module, name string, args ...uint64) (uint64, error) {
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
