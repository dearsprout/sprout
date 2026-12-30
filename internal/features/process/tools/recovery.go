package tools

import (
	"context"
	processcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/process"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

// Recover a previously committed exec result even when no process execution
// service is currently configured. The authoritative store checks the current
// lease, exact checkpoint, call hash and owner; this exposes no new tool schema.
func (r *Tools) RecoverProcessReply(ctx context.Context, work workdata.Work, call rttool.Call) (string, bool, error) {
	if processcontract.IsControl(call.Name) {
		if store, ok := r.Store.(interface {
			ProcessControlReply(context.Context, workdata.Work, rttool.Call) (string, bool, error)
		}); ok {
			return store.ProcessControlReply(ctx, work, call)
		}
		return "", false, nil
	}
	if store, ok := r.Store.(interface {
		ProcessModelReply(context.Context, workdata.Work, rttool.Call) (string, bool, error)
	}); ok {
		return store.ProcessModelReply(ctx, work, call)
	}
	store, ok := r.Store.(interface {
		ProcessToolReply(context.Context, workdata.Work, rttool.Call) (string, bool, error)
	})
	if !ok {
		return "", false, nil
	}
	return store.ProcessToolReply(ctx, work, call)
}
