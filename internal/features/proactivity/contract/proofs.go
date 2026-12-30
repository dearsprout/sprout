package contract

import (
	"context"
	"time"
)

type PublicResearchProofKey struct{}

type PublicResearchProof struct {
	Session, Source string
	At              time.Time
}

func PublicProofID(session string, source PublicSource) string {
	return session + "\x00" + Digest(source)
}

func PublicResearchProven(ctx context.Context, session string, sources []PublicSource) bool {
	if len(sources) > 9 {
		return false
	}
	proofs, _ := ctx.Value(PublicResearchProofKey{}).(map[string]PublicResearchProof)
	for _, source := range sources {
		if !source.Valid(time.Now()) {
			return false
		}
		proof, ok := proofs[PublicProofID(session, source)]
		age := time.Since(proof.At)
		if !ok || proof.Session != session || proof.Source != Digest(source) || age < 0 || age > 30*time.Second {
			return false
		}
	}
	return true
}

type ConnectorResearchProofKey struct{}

type ConnectorResearchProof struct {
	Source string
	At     time.Time
}

func ConnectorResearchProven(ctx context.Context, sources []ConnectorSource, runs ...ScheduledReads) bool {
	proofs, _ := ctx.Value(ConnectorResearchProofKey{}).(map[string]ConnectorResearchProof)
	proven := func(id, digest string) bool {
		proof, ok := proofs[id]
		return ok && proof.Source == digest && time.Since(proof.At) <= 15*time.Second
	}
	for _, source := range sources {
		if !proven(source.ID, Digest(source)) {
			return false
		}
	}
	for _, run := range runs {
		if !proven(run.Key(), Digest(run)) {
			return false
		}
	}
	return true
}

// Direct reads belong only to their run. They never enter the primary
// session's pool of synchronized connector observations.
type ScheduledReads struct {
	SessionID, WorkID string
	Digests           []string
}

func (r ScheduledReads) Key() string { return "scheduled:" + r.WorkID }

func (r *ScheduledReads) Add(step int, id, evidence, text string) {
	r.Digests = append(r.Digests, Digest([]any{step, id, evidence, text}))
}
