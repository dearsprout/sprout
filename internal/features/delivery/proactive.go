package delivery

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/shared/quota"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

func Dispatch(ctx context.Context, now time.Time, queue deliverydata.Queue, review deliverydata.Reviewer) error {
	if review == nil {
		return nil
	}
	empty := errors.New("empty delivery queue")
	pipeline := Pipeline[proactivitydata.DeliveryPacket, proactivitydata.DeliveryDecision]{
		Execute: func(ctx context.Context) (proactivitydata.DeliveryPacket, *proactivitydata.DeliveryDecision, error) {
			packet, d, err := queue.ClaimProactiveDelivery(ctx, now)
			if err == nil && packet.Key == "" {
				err = empty
			}
			return packet, d, err
		},
		Check: func(ctx context.Context, packet proactivitydata.DeliveryPacket) error {
			check, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := queue.CheckDeliverySources(check, packet)
			cancel()
			if err != nil {
				return err
			}
			return queue.ValidateProactiveDeliverySnapshot(ctx, packet)
		},
		Resolve: review,
		Save:    queue.SaveDelivery,
		Outbox:  queue.PublishDelivery,
		Fail: func(ctx context.Context, packet proactivitydata.DeliveryPacket, cause error) error {
			if errors.Is(cause, quota.ErrPaused) {
				if q, ok := queue.(interface {
					PauseDelivery(context.Context, proactivitydata.DeliveryPacket) error
				}); ok {
					return q.PauseDelivery(ctx, packet)
				}
				return cause
			}
			settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			permanent := errors.Is(cause, connector.ErrPermissionDenied) || errors.Is(cause, skills.ErrUnavailable) || errors.Is(cause, recorderr.ErrConflict) || errors.Is(cause, recorderr.ErrInvalid)
			if err := queue.RejectDelivery(settle, packet, permanent); err != nil {
				return err
			}
			return cause
		},
	}
	err := pipeline.Run(ctx)
	if errors.Is(err, empty) {
		return nil
	}
	return err
}
