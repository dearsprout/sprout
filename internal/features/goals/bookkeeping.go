package goals

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Bookkeeper struct {
	Store   data.BookkeepingStore
	Observe func(context.Context, string, any) (json.RawMessage, error)
}

type candidate struct {
	Fact     string          `json:"fact"`
	Evidence []data.Citation `json:"evidence"`
}
type assignment struct {
	GoalID      string `json:"goalId,omitempty"`
	TrackingKey string `json:"trackingKey,omitempty"`
	Title       string `json:"title,omitempty"`
	Indexes     []int  `json:"indexes"`
}
type responsibility struct {
	record     data.Record
	candidates []candidate
	spans      []span
}
type decision struct {
	Status         string          `json:"status"`
	Summary        string          `json:"summary"`
	Body           string          `json:"body"`
	Activities     []data.Activity `json:"activities"`
	FollowUpAt     json.RawMessage `json:"followUpAt"`
	StatusEvidence *data.Citation  `json:"statusEvidence"`
}

func (b Bookkeeper) Execute(ctx context.Context, w workdata.Work) error {
	l, err := b.Store.LoadBookkeeping(ctx, w, time.Now().UTC())
	if err != nil {
		return err
	}
	var postings []data.Posting
	if slices.ContainsFunc(l.Messages, func(m data.Statement) bool { return m.Role == "user" }) {
		groups, err := b.reconcile(ctx, l)
		if err != nil {
			return err
		}
		for _, g := range groups {
			op, ok, err := b.evaluate(ctx, l, g)
			if err != nil {
				return err
			}
			if ok {
				postings = append(postings, op)
			}
		}
	}
	postings, err = b.pulse(ctx, l, postings)
	if err != nil {
		return err
	}
	return b.Store.CommitBookkeeping(ctx, w, l, postings)
}

func (b Bookkeeper) ask(ctx context.Context, step string, input any) (json.RawMessage, error) {
	return b.Observe(ctx, promptdata.Resolve(ctx, "goals/ledger")+"\n"+promptdata.Resolve(ctx, "goals/"+step), input)
}

// A malformed element is local to its responsibility. An unreadable envelope
// cannot attest that the conversation window was actually processed.
func items[T any](raw json.RawMessage, name string, limit int) ([]T, error) {
	var envelope map[string]json.RawMessage
	var rows []json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope[name], &rows) != nil || rows == nil || len(rows) > limit {
		return nil, recorderr.ErrInvalid
	}
	out := make([]T, len(rows))
	for i, row := range rows {
		var value T
		if json.Unmarshal(row, &value) == nil {
			out[i] = value
		}
	}
	return out, nil
}

func (b Bookkeeper) reconcile(ctx context.Context, l data.Ledger) ([]responsibility, error) {
	// Carry only the fields needed to match responsibilities. Detailed
	// history and private review times belong to evaluate and pulse.
	type topic struct {
		ID          string      `json:"id"`
		Source      data.Source `json:"source"`
		TrackingKey string      `json:"trackingKey,omitempty"`
		Status      string      `json:"status"`
		Title       string      `json:"title"`
		Body        string      `json:"body"`
		Summary     string      `json:"summary"`
	}
	inventory := make([]topic, 0, len(l.Inventory))
	for _, r := range l.Inventory {
		inventory = append(inventory, topic{r.ID, r.Source, r.TrackingKey, r.Status, r.Title, bounded(r.Body, 256), bounded(r.Summary, 256)})
	}
	candidates := []candidate{}
	for start := 0; start < len(l.Messages); start += 12 {
		end := min(start+12, len(l.Messages))
		messages := slices.Clone(l.Messages[start:end])
		for i := range messages {
			messages[i].Text = bounded(messages[i].Text, 8192)
		}
		raw, err := b.ask(ctx, "reconcile", map[string]any{"observedAt": l.ObservedAt, "messages": messages, "inventory": inventory, "previous": candidates})
		if err != nil {
			return nil, err
		}
		next, err := items[candidate](raw, "candidates", 32)
		if err != nil {
			return nil, err
		}
		candidates = []candidate{}
		for _, c := range next {
			if _, ok := allocate(l.Messages[:end], c.Evidence); ok && text(c.Fact, 2048) {
				candidates = append(candidates, c)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	raw, err := b.ask(ctx, "group", map[string]any{"inventory": inventory, "candidates": candidates})
	if err != nil {
		return nil, err
	}
	groups, err := items[assignment](raw, "groups", 32)
	if err != nil {
		return nil, err
	}
	return groupCandidates(l, candidates, groups), nil
}

func groupCandidates(l data.Ledger, candidates []candidate, assignments []assignment) []responsibility {
	byID, byKey := map[string]data.Record{}, map[string]data.Record{}
	covered := map[string]bool{}
	for _, r := range l.Inventory {
		byID[r.ID] = r
		if r.Source == data.AssistantTracking && r.TrackingKey != "" {
			byKey[r.TrackingKey] = r
		}
		if r.Source == data.UserGoal {
			covered[strings.ToLower(strings.TrimSpace(r.Title))] = true
		}
	}
	var groups []responsibility
	indexes := map[string]int{}
	for _, a := range assignments {
		r, exists := byID[a.GoalID]
		if a.GoalID != "" {
			if !exists || r.Source != data.AssistantTracking || a.TrackingKey != "" {
				continue
			}
		} else {
			if !data.ValidTrackingKey(a.TrackingKey) {
				continue
			}
			r, exists = byKey[a.TrackingKey]
			if !exists {
				if !text(a.Title, data.MaxTitleBytes) || covered[strings.ToLower(strings.TrimSpace(a.Title))] {
					continue
				}
				r.Goal = data.Goal{ID: data.TrackingID(a.TrackingKey), SourceSessionID: l.SessionID, Title: a.Title, TrackingKey: a.TrackingKey, Source: data.AssistantTracking, Status: data.Active, AttentionKind: data.NoAttention}
				if _, taken := byID[r.ID]; taken {
					continue
				}
			}
		}
		if len(a.Indexes) == 0 || len(a.Indexes) > 32 {
			continue
		}
		var add []candidate
		for _, i := range a.Indexes {
			if i < 0 || i >= len(candidates) {
				add = nil
				break
			}
			add = append(add, candidates[i])
		}
		if len(add) == 0 {
			continue
		}
		idx, found := indexes[r.ID]
		if !found {
			idx = len(groups)
			indexes[r.ID] = idx
			groups = append(groups, responsibility{record: r})
		}
		g := &groups[idx]
		for _, c := range add {
			spans, _ := allocate(l.Messages, c.Evidence)
			duplicate := false
			for _, s := range spans {
				for _, u := range g.spans {
					if u.overlaps(s) {
						duplicate = true
					}
				}
			}
			if !duplicate {
				g.candidates = append(g.candidates, c)
				g.spans = append(g.spans, spans...)
			}
		}
	}
	// Different responsibilities may share a message, never a span.
	ambiguous := map[int]bool{}
	for i, g := range groups {
		for j, other := range groups[:i] {
			conflict := g.record.Revision == 0 && other.record.Revision == 0 && strings.EqualFold(strings.TrimSpace(g.record.Title), strings.TrimSpace(other.record.Title))
			for _, s := range g.spans {
				for _, t := range other.spans {
					if s.overlaps(t) {
						conflict = true
					}
				}
			}
			if conflict {
				ambiguous[i] = true
				ambiguous[j] = true
			}
		}
	}
	var out []responsibility
	for i, g := range groups {
		if !ambiguous[i] && len(g.spans) > 0 {
			out = append(out, g)
		}
	}
	return out
}

func (b Bookkeeper) evaluate(ctx context.Context, l data.Ledger, g responsibility) (data.Posting, bool, error) {
	var op data.Posting
	raw, err := b.ask(ctx, "evaluate", map[string]any{"observedAt": l.ObservedAt, "record": g.record, "candidates": g.candidates})
	if err != nil {
		return op, false, err
	}
	var d decision
	if json.Unmarshal(raw, &d) != nil || !text(d.Summary, data.MaxSummaryBytes) {
		return op, false, nil
	}
	r := g.record
	activities, ok := validatedActivities(l, g, d.Activities)
	if !ok {
		return op, false, nil
	}
	after := r.Goal
	after.Summary = d.Summary
	if r.Revision == 0 {
		if data.ValidateText(d.Body) != nil || d.Status != "" && d.Status != data.Active {
			return op, false, nil
		}
		after.Body = d.Body
	} else if d.Status != "" && d.Status != r.Status {
		if (r.Status == data.Completed || r.Status == data.Archived) && d.Status != data.Active || !validTransition(l, activities, d) {
			return op, false, nil
		}
		after.Status = d.Status
	} else if r.Status != data.Active && r.Status != data.Paused {
		return op, false, nil
	}
	if d.FollowUpAt != nil {
		var followUp *time.Time
		if json.Unmarshal(d.FollowUpAt, &followUp) != nil || followUp != nil && !followUp.After(l.ObservedAt) {
			return op, false, nil
		}
		after.FollowUpAt = followUp
	}
	if after.Status == data.Completed || after.Status == data.Archived {
		after.AttentionKind = data.NoAttention
		after.NextDueAt = nil
		after.FollowUpAt = nil
	}
	return data.Posting{Before: r, After: after, Activities: activities}, true, nil
}

func validTransition(l data.Ledger, activities []data.Activity, d decision) bool {
	switch d.Status {
	case data.Active, data.Paused, data.Completed, data.Archived:
	default:
		return false
	}
	if d.StatusEvidence == nil {
		return false
	}
	s, ok := locate(l.Messages, *d.StatusEvidence)
	if !ok {
		return false
	}
	for _, a := range activities {
		for _, c := range a.Evidence {
			owner, _ := locate(l.Messages, c)
			if owner.seq == s.seq && owner.start <= s.start && s.end <= owner.end {
				return true
			}
		}
	}
	return false
}

type review struct {
	ID            string     `json:"id"`
	Summary       string     `json:"summary"`
	AttentionKind string     `json:"attentionKind"`
	NextDueAt     *time.Time `json:"nextDueAt"`
}

func (b Bookkeeper) pulse(ctx context.Context, l data.Ledger, ops []data.Posting) ([]data.Posting, error) {
	var batch []data.Record
	pending := map[string]int{}
	for i, op := range ops {
		pending[op.After.ID] = i
		if op.After.Status != data.Active && op.After.Status != data.Paused {
			continue
		}
		r := op.Before
		r.Goal = op.After
		for _, a := range op.Activities {
			r.Recent = append([]data.Entry{{Body: a.Body, Kind: data.Progress, At: l.ObservedAt}}, r.Recent...)
		}
		batch = append(batch, r)
	}
	n := 0
	for _, r := range l.Inventory {
		if _, ok := pending[r.ID]; ok || r.Status != data.Active && r.Status != data.Paused {
			continue
		}
		if !due(r.FollowUpAt, l.ObservedAt) && r.ReviewedAt != nil && r.ReviewedAt.Add(data.PulsePeriod).After(l.ObservedAt) {
			continue
		}
		batch = append(batch, r)
		n++
		if n == data.PulseSize {
			break
		}
	}
	for len(batch) > 0 {
		chunk := batch[:min(len(batch), data.PulseSize)]
		batch = batch[len(chunk):]
		raw, err := b.ask(ctx, "pulse", map[string]any{"observedAt": l.ObservedAt, "records": chunk})
		if err != nil {
			if ctx.Err() != nil || len(l.Messages) == 0 && len(ops) == 0 {
				return nil, err
			}
			// A private review failure must not lose accepted transcript work.
			break
		}
		reviews, err := items[review](raw, "reviews", data.PulseSize)
		if err != nil {
			continue
		}
		for _, r := range chunk {
			var match *review
			for i := range reviews {
				if reviews[i].ID == r.ID {
					if match != nil {
						match = nil
						break
					}
					match = &reviews[i]
				}
			}
			if match == nil || !text(match.Summary, data.MaxSummaryBytes) {
				continue
			}
			next := r.Goal
			next.Summary = match.Summary
			if next.Source == data.AssistantTracking {
				switch match.AttentionKind {
				case data.ActionRequired, data.NewInformation, data.NoAttention:
				default:
					continue
				}
				next.AttentionKind = match.AttentionKind
				next.NextDueAt = match.NextDueAt
				if due(next.FollowUpAt, l.ObservedAt) {
					next.FollowUpAt = nil
				}
			}
			if idx, ok := pending[r.ID]; ok {
				ops[idx].After = next
				ops[idx].Reviewed = true
			} else {
				ops = append(ops, data.Posting{Before: r, After: next, Reviewed: true})
			}
		}
	}
	return ops, nil
}
func due(t *time.Time, now time.Time) bool { return t != nil && !t.After(now) }
