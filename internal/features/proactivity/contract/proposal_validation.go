package contract

import (
	"fmt"
	"strings"
	"time"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (p Packet) CitationsValid(citations []Citation) bool {
	p = p.WithLocalEvidence()
	if len(citations) == 0 || len(citations) > 8 {
		return false
	}
	seen := map[string]bool{}
	for _, c := range citations {
		if seen[c.MessageID] || !Text(c.Quote, 2048) {
			return false
		}
		seen[c.MessageID] = true
		valid := false
		for _, m := range p.Messages {
			if m.ID == c.MessageID && m.Role == "user" && strings.Contains(m.Text, c.Quote) {
				valid = true
				break
			}
		}
		if !valid {
			return false
		}
	}
	return true
}

func (p Packet) Validate(v Proposal) error {
	if !p.LocalResearch.Valid(p.SessionID) || p.LocalResearch != nil && p.LocalResearch.Maintenance {
		return recorderr.ErrInvalid
	}
	p = p.WithLocalEvidence()
	invalid := func() error { return fmt.Errorf("%w: ungrounded background proposal", recorderr.ErrInvalid) }
	// Retrieval can finish after ObservedAt; wall-clock freshness is rechecked
	// atomically at apply/delivery. Here validate the immutable evidence shape.
	at := p.ObservedAt
	if p.Research != nil {
		for _, t := range p.Research.Topics {
			if t.FinishedAt.After(at) {
				at = t.FinishedAt
			}
		}
	}
	if !p.SourcesCurrent(v, at) || !p.ConnectorEvidenceCurrent(v, at) {
		return invalid()
	}
	if len(v.Opportunities) > 3 || len(v.Ideas) > 3 || len(v.RetireIdeas) > 8 {
		return invalid()
	}
	keys := map[string]bool{}
	for _, o := range v.Opportunities {
		start := p.ObservedAt
		if o.NotBefore != nil {
			if o.NotBefore.Before(start) || o.NotBefore.After(start.Add(7*24*time.Hour)) {
				return invalid()
			}
			start = *o.NotBefore
		}
		grounded := p.CitationsValid(o.Evidence)
		// A newly authorized external fact may merit a heads-up or prepared
		// offer without a prior user message. Follow-ups still require user words.
		if !p.AppCitationsValid(o.EvidenceApps) {
			return invalid()
		}
		if len(o.Evidence) == 0 && o.Kind != "follow_up" {
			grounded = len(o.EvidenceConnectorIDs) > 0 || o.Kind == "offer" && len(o.EvidenceApps) > 0
		}
		if !Key(o.Key) || keys[o.Key] || !Text(o.Text, 4096) || !Text(o.Reason, 1024) || !grounded ||
			(o.Kind != "heads_up" && o.Kind != "offer" && o.Kind != "follow_up") || !o.ExpiresAt.After(start) || o.ExpiresAt.After(start.Add(24*time.Hour)) {
			return invalid()
		}
		keys[o.Key] = true
	}
	seen := map[string]bool{}
	for _, idea := range v.Ideas {
		if expiry := idea.Detail.ExpiresAt; expiry != nil && !expiry.After(at) {
			return invalid()
		}
		if idea.SceneDate != "" {
			local, err := time.Parse(time.RFC3339, p.LocalTime)
			if err != nil || local.Format(time.DateOnly) != idea.SceneDate || idea.Detail.ExpiresAt == nil {
				return invalid()
			}
		}
		if idea.SceneDate == "" && len(idea.EvidenceMessageIDs) == 0 && idea.EvidenceContext == nil && len(idea.EvidenceConnectorIDs) == 0 || len(idea.EvidenceMessageIDs) > 8 {
			return invalid()
		}
		if c := idea.EvidenceContext; c != nil {
			if p.UserContext == nil || p.UserContext.Unavailable || c.Version != p.UserContext.Version ||
				!Text(c.Quote, 2048) || !strings.Contains(p.UserContext.Memory, c.Quote) {
				return invalid()
			}
		}
		for _, id := range idea.EvidenceMessageIDs {
			found := false
			for _, m := range p.Messages {
				if m.ID == id && m.Role == "user" {
					found = true
					break
				}
			}
			if !found {
				return invalid()
			}
		}
	}
	seen = map[string]bool{}
	for _, r := range v.RetireIdeas {
		if seen[r.Key] || !p.CitationsValid(r.Evidence) {
			return invalid()
		}
		seen[r.Key] = true
		found := false
		for _, i := range p.IdeaHistory {
			if i.Key == r.Key && i.Active {
				for _, c := range r.Evidence {
					for _, m := range p.Messages {
						if m.ID == c.MessageID && m.At.After(i.CreatedAt) {
							found = true
						}
					}
				}
			}
		}
		if !found {
			return invalid()
		}
	}
	return nil
}

func (p Proposal) Selected(s Selection) ([]Opportunity, error) {
	if !Text(s.Reason, 2048) || len(s.Keys) > 1 || len(s.Keys) > len(p.Opportunities) {
		return nil, recorderr.ErrInvalid
	}
	seen := map[string]bool{}
	out := []Opportunity{}
	for _, key := range s.Keys {
		if seen[key] {
			return nil, recorderr.ErrInvalid
		}
		seen[key] = true
		found := false
		for _, o := range p.Opportunities {
			if o.Key == key {
				out = append(out, o)
				found = true
				break
			}
		}
		if !found {
			return nil, recorderr.ErrInvalid
		}
	}
	return out, nil
}

func (p *Proposal) FilterOutputs(s Selection) error {
	ideasOut := []ideasdata.Proposal{}
	seen := map[string]bool{}
	for _, key := range s.IdeaKeys {
		if seen[key] {
			return recorderr.ErrInvalid
		}
		seen[key] = true
		found := false
		for _, i := range p.Ideas {
			if i.Key == key {
				ideasOut = append(ideasOut, i)
				found = true
				break
			}
		}
		if !found {
			return recorderr.ErrInvalid
		}
	}
	p.Ideas = ideasOut
	retired := []IdeaRetirement{}
	seen = map[string]bool{}
	for _, key := range s.RetireIdeaKeys {
		if seen[key] {
			return recorderr.ErrInvalid
		}
		seen[key] = true
		found := false
		for _, r := range p.RetireIdeas {
			if r.Key == key {
				retired = append(retired, r)
				found = true
				break
			}
		}
		if !found {
			return recorderr.ErrInvalid
		}
	}
	p.RetireIdeas = retired
	return nil
}
