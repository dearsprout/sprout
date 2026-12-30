package update

import (
	"context"
	"time"

	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func (s *Service) UpdateCheck(ctx context.Context) (any, error) {
	status, err := s.Check(ctx)
	if err != nil {
		return nil, tool.InputError(failure(err).Message)
	}
	return status, nil
}

func (s *Service) UpdateApply(ctx context.Context, i a.Invocation) (any, error) {
	if !i.MainText() || i.Authorization.Approval == nil {
		return nil, tool.InputError("升级需要在主聊界面确认。")
	}
	status, err := s.submit(ctx, &i, false)
	if err != nil {
		return nil, tool.InputError(failure(err).Message)
	}
	id := status.OperationID
	defer s.pending.Delete(id)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
			current := s.Status()
			if current.OperationID != id {
				if current.LastResult != nil && current.LastResult.ID == id {
					return current.LastResult, nil
				}
				return nil, tool.InputError("未能确认本次升级结果。")
			}
		}
	}
}
