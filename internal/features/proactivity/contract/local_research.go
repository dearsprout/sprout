package contract

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const LocalResearchVersion = 1

const LocalQueryLimit = 3

const LocalResultLimit = 8

// LocalResearch records immutable bounded reads, never permission to perform
// an action. Baseline binds the complete values behind the recent projection.
type LocalResearch struct {
	Version       int           `json:"version"`
	Maintenance   bool          `json:"maintenance,omitempty"`
	ReviewSources []LocalSource `json:"reviewSources,omitempty"`
	Baseline      []LocalSource `json:"baseline,omitempty"`
	Searches      []LocalSearch `json:"searches"`
}

type LocalQuery struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	GoalID string `json:"goalId,omitempty"`
}

func (q LocalQuery) Key() string {
	return q.Kind + "\x00" + strings.ToLower(strings.Join(strings.Fields(q.Text), " ")) + "\x00" + q.GoalID
}

func (q LocalQuery) Valid() bool {
	if q.Kind != "messages" && q.Kind != "goals" && q.Kind != "progress" {
		return false
	}
	if q.GoalID != "" && (!Text(q.GoalID, 128) || q.Kind == "messages") {
		return false
	}
	return Text(q.Text, 240) && utf8.RuneCountInString(strings.TrimSpace(q.Text)) >= 2 && !strings.ContainsFunc(q.Text, unicode.IsControl) || q.Text == "" && q.GoalID != ""
}

type LocalSearch struct {
	Query   LocalQuery    `json:"query"`
	ReadAt  time.Time     `json:"readAt"`
	Sources []LocalSource `json:"sources"`
}

type LocalSource struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	SessionID string          `json:"sessionId"`
	Digest    string          `json:"digest"`
	Message   *Message        `json:"message,omitempty"`
	Goal      *goalsdata.Goal `json:"goal,omitempty"`
	Progress  *GoalProgress   `json:"progress,omitempty"`
}

func (s LocalSource) Valid(sessionID string) bool {
	if s.SessionID != sessionID || sessionID == "" || len(s.Digest) != 64 {
		return false
	}
	switch s.Kind {
	case "messages":
		return s.Message != nil && s.Goal == nil && s.Progress == nil && s.ID == "message:"+s.Message.ID && (s.Message.Role == "user" || s.Message.Role == "assistant") && len(s.Message.Text) <= 8192
	case "goals":
		return s.Goal != nil && s.Message == nil && s.Progress == nil && s.ID == "goal:"+s.Goal.ID && len(s.Goal.Body) <= 8192
	case "progress":
		return s.Progress != nil && s.Message == nil && s.Goal == nil && s.ID == "progress:"+s.Progress.GoalID+":"+s.Progress.ID && len(s.Progress.Body) <= 8192
	}
	return false
}

func (r *LocalResearch) Valid(sessionID string) bool {
	if r == nil {
		return true
	}
	if r.Version != LocalResearchVersion || len(r.Searches) > LocalQueryLimit || len(r.Baseline) > 160 && !r.Maintenance || len(r.Baseline) > 320 || len(r.ReviewSources) > 24 || !r.Maintenance && len(r.ReviewSources) > 0 {
		return false
	}
	for _, s := range append(append([]LocalSource{}, r.Baseline...), r.ReviewSources...) {
		if !s.Valid(sessionID) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, q := range r.Searches {
		if !q.Query.Valid() || q.ReadAt.IsZero() || seen[q.Query.Key()] || len(q.Sources) > LocalResultLimit {
			return false
		}
		seen[q.Query.Key()] = true
		ids := map[string]bool{}
		for _, s := range q.Sources {
			if !s.Valid(sessionID) || s.Kind != q.Query.Kind || ids[s.ID] {
				return false
			}
			ids[s.ID] = true
		}
	}
	return true
}

func (r *LocalResearch) Sources() []LocalSource {
	if r == nil {
		return nil
	}
	out := append([]LocalSource{}, r.Baseline...)
	out = append(out, r.ReviewSources...)
	for _, s := range r.Searches {
		out = append(out, s.Sources...)
	}
	return out
}

// WithLocalEvidence is a copied projection. It never changes the signed recent
// packet or the durable read record. A directed read can expose a longer body.
func (p Packet) WithLocalEvidence() Packet {
	p.Messages = append([]Message{}, p.Messages...)
	p.Goals = append([]goalsdata.Goal{}, p.Goals...)
	p.Progress = append([]GoalProgress{}, p.Progress...)
	if p.LocalResearch == nil {
		return p
	}
	for _, q := range p.LocalResearch.Searches {
		for _, s := range q.Sources {
			switch {
			case s.Message != nil:
				found := false
				for i := range p.Messages {
					if p.Messages[i].ID == s.Message.ID {
						p.Messages[i] = *s.Message
						found = true
						break
					}
				}
				if !found {
					p.Messages = append(p.Messages, *s.Message)
				}
			case s.Goal != nil:
				found := false
				for i := range p.Goals {
					if p.Goals[i].ID == s.Goal.ID {
						p.Goals[i] = *s.Goal
						found = true
						break
					}
				}
				if !found {
					p.Goals = append(p.Goals, *s.Goal)
				}
			case s.Progress != nil:
				found := false
				for i := range p.Progress {
					if p.Progress[i].ID == s.Progress.ID && p.Progress[i].GoalID == s.Progress.GoalID {
						p.Progress[i] = *s.Progress
						found = true
						break
					}
				}
				if !found {
					p.Progress = append(p.Progress, *s.Progress)
				}
			}
		}
	}
	sort.SliceStable(p.Messages, func(i, j int) bool { return p.Messages[i].At.Before(p.Messages[j].At) })
	return p
}
