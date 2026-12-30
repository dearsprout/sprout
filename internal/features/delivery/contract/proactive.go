package contract

import (
	"context"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"time"
)

// Queue commits each transition independently. A claim can carry an existing
// decision after a restart or quiet-hours deferral, so resolution is idempotent.
type Queue interface {
	ClaimProactiveDelivery(context.Context, time.Time) (proactivitydata.DeliveryPacket, *proactivitydata.DeliveryDecision, error)
	CheckDeliverySources(context.Context, proactivitydata.DeliveryPacket) error
	ValidateProactiveDeliverySnapshot(context.Context, proactivitydata.DeliveryPacket) error
	SaveDelivery(context.Context, proactivitydata.DeliveryPacket, proactivitydata.DeliveryDecision) error
	PublishDelivery(context.Context, proactivitydata.DeliveryPacket, proactivitydata.DeliveryDecision) error
	RejectDelivery(context.Context, proactivitydata.DeliveryPacket, bool) error
}

type Reviewer func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error)
