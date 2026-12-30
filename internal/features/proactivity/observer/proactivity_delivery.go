package observer

import (
	"context"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func ProactiveDeliveryPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/delivery")
}

func ProactiveDeliveryReviewPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/delivery-review")
}

// ReviewProactiveDelivery performs no writes or actions. The store owns lease,
// context, source and dependency checks before and after these bounded calls.
func (r *Service) ReviewProactiveDelivery(ctx context.Context, packet proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
	ctx = r.BindAgent(ctx, workdata.Work{Submission: workdata.Submission{Kind: workdata.KindProactivity}})
	var decision proactivitydata.DeliveryDecision
	var err error
	ctx, err = r.deliveryPromptContext(ctx, packet)
	if err != nil {
		return decision, err
	}
	check := func() error {
		if err := r.ValidateProactiveCapabilities(ctx, packet.SessionID, packet.CapabilityResearch); err != nil {
			return err
		}
		if store, ok := r.Store.(interface {
			ValidateProactiveDeliverySnapshot(context.Context, proactivitydata.DeliveryPacket) error
		}); ok {
			return store.ValidateProactiveDeliverySnapshot(ctx, packet)
		}
		return nil
	}
	if err := check(); err != nil {
		return decision, err
	}
	if err := r.BoundedJSON(r.Stage(ctx, "delivery"), packet.Model, ProactiveDeliveryPrompt(ctx), packetInput(packet.Context, proactivity.DeliveryModelInput(packet)), &decision, 25*time.Second); err != nil {
		return decision, err
	}
	if err := check(); err != nil {
		return proactivitydata.DeliveryDecision{}, err
	}
	if !proactivitydata.Text(decision.Reason, 2048) {
		decision.Reason = ""
		if !decision.Send {
			decision.Reason = "delivery_declined"
		}
	}
	if err := decision.Validate(); err != nil || !decision.Send {
		return decision, err
	}
	var review struct {
		Approved bool   `json:"approved"`
		Reason   string `json:"reason"`
	}
	input := struct {
		Evidence any    `json:"evidence"`
		Text     string `json:"proposedText"`
	}{proactivity.DeliveryModelInput(packet), decision.Text}
	if err := r.BoundedJSON(r.Stage(ctx, "delivery-review"), packet.Model, ProactiveDeliveryReviewPrompt(ctx), packetInput(packet.Context, input), &review, 25*time.Second); err != nil {
		return proactivitydata.DeliveryDecision{}, err
	}
	if err := check(); err != nil {
		return proactivitydata.DeliveryDecision{}, err
	}
	if !review.Approved {
		if !proactivitydata.Text(review.Reason, 2048) {
			review.Reason = "delivery_review_declined"
		}
		return proactivitydata.DeliveryDecision{Reason: review.Reason}, nil
	}
	return decision, nil
}

// Delivery runs from an outbox callback, outside the original work lease. Read
// that work's saved revision rather than activating whatever bundle is current
// when the delivery is retried. A missing binding is not recoverable.
func (r *Service) deliveryPromptContext(ctx context.Context, packet proactivitydata.DeliveryPacket) (context.Context, error) {
	store := r.Store
	if packet.SessionID == "" || packet.WorkID == "" {
		return ctx, errors.New("delivery prompt snapshot requires originating work")
	}
	raw, err := store.WorkPrompts(ctx, packet.SessionID, packet.WorkID)
	if err != nil {
		return ctx, err
	}
	if len(raw) == 0 {
		return ctx, errors.New("delivery prompt snapshot is not recoverable")
	}
	snapshot, err := prompt.Decode(raw)
	if err != nil {
		return ctx, err
	}
	return prompt.WithSnapshot(ctx, snapshot), nil
}
