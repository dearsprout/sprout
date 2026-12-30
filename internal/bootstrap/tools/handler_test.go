package tools

import (
	"context"

	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func (r *Registry) Execute(ctx context.Context, w workdata.Work, c rttool.Call) string {
	return r.handle(ctx, w, c, permissions.Action{}).Content
}

func (r *Registry) ExecuteAuthorized(ctx context.Context, w workdata.Work, c rttool.Call, a permissions.Action) assistantdata.Result {
	return r.handle(ctx, w, c, a)
}

func (r *Registry) handle(ctx context.Context, w workdata.Work, c rttool.Call, a permissions.Action) assistantdata.Result {
	e, ok := r.LookupEntry(c.Name)
	if !ok {
		return assistantdata.Result{Content: rttool.ErrorResult("tool is unavailable for this work item"), Outcome: toolresult.ToolNotDispatched}
	}
	return dispatch.Execute(e, ctx, w, c, a)
}
