package delivery

import (
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"context"
	"testing"
	"time"
)

type deferredQueue struct {
	deliverydata.Queue
	checked, sent bool
}

func (q *deferredQueue) ClaimProactiveDelivery(context.Context, time.Time) (proactivitydata.DeliveryPacket, *proactivitydata.DeliveryDecision, error) {
	return proactivitydata.DeliveryPacket{Key: "deferred"}, &proactivitydata.DeliveryDecision{Send: true, Text: "approved"}, nil
}
func (q *deferredQueue) CheckDeliverySources(context.Context, proactivitydata.DeliveryPacket) error {
	return nil
}
func (q *deferredQueue) ValidateProactiveDeliverySnapshot(context.Context, proactivitydata.DeliveryPacket) error {
	q.checked = true
	return nil
}
func (q *deferredQueue) PublishDelivery(_ context.Context, p proactivitydata.DeliveryPacket, d proactivitydata.DeliveryDecision) error {
	q.sent = q.checked && p.Key == "deferred" && d.Send && d.Text == "approved"
	return nil
}
func TestDeferredDecisionRecheckedWithoutSecondReview(t *testing.T) {
	q := new(deferredQueue)
	err := Dispatch(context.Background(), time.Now(), q, func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		t.Fatal("already resolved")
		return proactivitydata.DeliveryDecision{}, nil
	})
	if err != nil || !q.sent {
		t.Fatalf("dispatch: %+v %v", q, err)
	}
}
