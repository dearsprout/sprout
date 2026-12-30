package proactivity

import (
	"context"
	"time"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func RejectionReason(s data.Selection, key string) string {
	for _, r := range s.Rejections {
		if r.Key == key && data.Text(r.Reason, 2048) {
			return r.Reason
		}
	}
	return s.Reason
}

func SettleSelection(ctx context.Context, s *data.PreparedSelection) error {
	public, bad := s.Public, s.Bad
	p, proposal, selection := &s.Packet, &s.Proposal, &s.Selection
	// Proofs may age out while waiting for the writer or checking other
	// candidates. Settle each binding again inside the publication transaction.
	for _, source := range public {
		if bad[source.ID] == "" && !data.PublicResearchProven(ctx, p.SessionID, []data.PublicSource{source}) {
			bad[source.ID] = "public_expired"
			telemetry.Logger(ctx).InfoContext(ctx, data.EvidenceChangeEvent, "reason", "public_expired")
		}
	}
	for _, source := range data.PublicPacketSources(*p) {
		if !source.ExpiresAt.After(time.Now()) {
			bad[source.ID] = "public_expired"
		}
	}
	if bad.Remove(p, proposal, selection) {
		selected, err := proposal.Selected(*selection)
		s.Selected = selected
		if err != nil {
			return err
		}
	}
	return nil
}

func NextEvaluation(p data.Packet) *data.Evaluation {
	evaluated := data.ProactiveSourceIDs(p)
	if p.Evaluation != nil {
		// Retain evaluated content identity when later observations
		// temporarily omit that source; renewal is not new content.
		for _, id := range p.Evaluation.Sources {
			found := false
			for _, currentID := range evaluated {
				found = found || currentID == id
			}
			if !found {
				evaluated = append(evaluated, id)
			}
		}
	}
	return &data.Evaluation{Core: data.Digest(p.Trigger), Sources: evaluated}
}

func PlanDelivery(s data.PreparedSelection, o data.Opportunity, now func() time.Time) (data.DeliveryPlan, error) {
	p := s.Packet
	chosen := map[string]bool{}
	for _, o := range s.Selected {
		chosen[o.Key] = true
	}

	status := "suppressed"
	if chosen[o.Key] {
		status = "pending"
	}
	if !o.ExpiresAt.After(now()) {
		status = "expired"
	}

	sources, err := p.Research.Sources(o.EvidenceSourceIDs, now())
	if err != nil {
		return data.DeliveryPlan{}, err
	}
	connectorSources, err := p.ConnectorEvidence(o.EvidenceConnectorIDs, now())
	if err != nil {
		return data.DeliveryPlan{}, err
	}
	// A model can omit a citation while still using private input.
	// Bind every unpublished output to all sources it actually saw.
	connectorSources = append([]data.ConnectorSource{}, p.ConnectorSources...)
	key := "proactive:" + data.Digest([]string{p.SessionID, o.Key})
	return data.DeliveryPlan{State: status, Key: key, Public: sources, Connectors: connectorSources}, nil
}

func DeliveryTime(o data.Opportunity, now time.Time) time.Time {
	when := now
	if o.NotBefore != nil && o.NotBefore.After(when) {
		when = *o.NotBefore
	}
	return when
}
