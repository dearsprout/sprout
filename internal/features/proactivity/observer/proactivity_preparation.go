package observer

import (
	"context"
	"encoding/json"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Current preparation always reasons about remaining work.
func ProactiveRemainingWorkPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/remaining-work")
}

// Keep model observations separate from the derived, admissible proposal.
// No rejected candidate is rewritten, guessed or sent back for a reroll.
type ProactivePreparationCheckpoint struct {
	Version    int             `json:"version"`
	Raw        json.RawMessage `json:"rawPreparation"`
	RawText    string          `json:"rawPreparationText,omitempty"`
	RawCalls   *ObservedCalls  `json:"preparationCalls,omitempty"`
	RawFailure string          `json:"preparationFailure,omitempty"`
	Rejected   []Rejection     `json:"rejected,omitempty"`
}

type Rejection struct {
	Stage  string `json:"stage"`
	Group  string `json:"group"`
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

func ProposalObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	return fields, true
}

// An oversized or malformed group cannot alter the other independently grounded
// groups. Duplicate keys are all rejected instead of arbitrarily choosing one.
func AdmittedCandidates[T any](p proactivitydata.Packet, stage, group string, raw json.RawMessage, limit int,
	key func(T) string, proposal func(T) proactivitydata.Proposal, extra func(T) error,
) ([]T, []Rejection) {
	var values []json.RawMessage
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	reject := func(index int, reason string) Rejection {
		return Rejection{stage, group, index, reason}
	}
	if json.Unmarshal(raw, &values) != nil {
		return nil, []Rejection{reject(-1, "malformed_group")}
	}
	if len(values) > limit {
		return nil, []Rejection{reject(-1, "group_limit")}
	}
	decoded := make([]T, len(values))
	valid := make([]bool, len(values))
	counts := map[string]int{}
	for i, v := range values {
		if string(v) != "null" && json.Unmarshal(v, &decoded[i]) == nil {
			valid[i] = true
		}
		if id := key(decoded[i]); id != "" {
			counts[id]++
		}
	}
	var out []T
	var rejected []Rejection
	for i, v := range decoded {
		reason := ""
		switch {
		case !valid[i]:
			reason = "malformed_candidate"
		case counts[key(v)] > 1:
			reason = "duplicate_key"
		case p.Validate(proposal(v)) != nil:
			reason = "invalid_evidence_or_state"
		case extra != nil && extra(v) != nil:
			reason = "invalid_contract"
		}
		if reason != "" {
			rejected = append(rejected, reject(i, reason))
		} else {
			out = append(out, v)
		}
	}
	return out, rejected
}

func FilterProactivePreparation(p proactivitydata.Packet, raw json.RawMessage) (proactivitydata.Proposal, []Rejection) {
	var out proactivitydata.Proposal
	var rejected []Rejection
	fields, ok := ProposalObject(raw)
	if !ok {
		rejected = append(rejected, Rejection{"prepare", "object", -1, "malformed_object"})
		fields = map[string]json.RawMessage{}
	}
	var bad []Rejection
	out.Opportunities, bad = AdmittedCandidates(p, "prepare", "opportunities", fields["opportunities"], 3,
		func(o proactivitydata.Opportunity) string { return o.Key }, func(o proactivitydata.Opportunity) proactivitydata.Proposal {
			return proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{o}}
		}, nil)
	return out, append(rejected, bad...)
}

func (r *Service) PrepareProactiveOutputs(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, save func() error) error {
	check := func() error { return r.checkpointEvidence(ctx, work, cp, save) }
	if cp.Preparation == nil {
		if err := check(); err != nil {
			return err
		}
		input := r.ModelInput(ctx, cp.Packet, cp.LocalReports)
		input.Ideas, input.IdeaHistory, input.IdeaFeedback, input.Capabilities = nil, nil, nil, nil
		prompt := ProactivePreparePrompt(ctx) + "\n" + ProactiveToolsContract(ctx) + "\n" + ProactiveRemainingWorkPrompt(ctx)
		raw, text, invalid, calls, err := r.ObserveJSON(r.Stage(ctx, "prepare"), work.Model, prompt, packetInput(input.Packet, input))
		if err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		cp.Preparation = &ProactivePreparationCheckpoint{Version: 1, Raw: raw, RawText: text, RawFailure: invalid, RawCalls: calls}
		if err := save(); err != nil {
			return err
		}
	}
	if err := check(); err != nil {
		return err
	}
	prepared := cp.Preparation
	if prepared.Version != 1 || !json.Valid(prepared.Raw) {
		return recorderr.ErrInvalid
	}
	proposal, rejected := FilterProactivePreparation(cp.Packet, prepared.Raw)
	if prepared.RawFailure != "" {
		rejected = append(rejected, Rejection{"prepare", "response", -1, prepared.RawFailure})
	}
	prepared.Rejected = rejected
	if err := cp.Packet.Validate(proposal); err != nil {
		return err
	}
	cp.Proposal = &proposal
	return save()
}
