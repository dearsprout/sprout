package contract

import "github.com/dearsprout/sprout/internal/shared/dom"

import "context"

type ApprovalInspector interface {
	InspectAction(context.Context, Action) (dom.PreparedTarget, error)
}

type approvedTargetKey struct{}
type ApprovedTarget struct {
	Signature     string
	AllowReviewed bool
}

func WithApprovedTarget(ctx context.Context, v ApprovedTarget) context.Context {
	return context.WithValue(ctx, approvedTargetKey{}, v)
}
func TargetApproval(ctx context.Context) ApprovedTarget {
	v, _ := ctx.Value(approvedTargetKey{}).(ApprovedTarget)
	return v
}
