package observer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func ProactiveLocalQueryPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/local-query")
}

func ProactiveLocalUserPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/local-user")
}

func ProactiveLocalGoalPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/local-goals")
}

type proactiveLocalStore interface {
	SearchProactiveLocal(context.Context, workdata.Work, proactivitydata.Packet, proactivitydata.LocalQuery) (proactivitydata.LocalSearch, error)
	ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error
}

// Findings are derived interpretations, never primary evidence or permission.
// They live in the model checkpoint rather than in the mutable goal ledger.
type LocalFinding struct {
	SourceID  string    `json:"sourceId"`
	Quote     string    `json:"quote"`
	Summary   string    `json:"summary"`
	Basis     string    `json:"basis"`
	Standing  string    `json:"standing"`
	Remaining string    `json:"remaining,omitempty"`
	IdeaKey   string    `json:"ideaKey,omitempty"`
	SourceAt  time.Time `json:"sourceAt,omitempty"`
}
type localReports struct {
	User  []LocalFinding `json:"userFindings"`
	Goals []LocalFinding `json:"goalFindings"`
}
type LocalReportSource struct {
	ID       string    `json:"id"`
	Text     string    `json:"text"`
	At       time.Time `json:"at,omitempty"`
	GoalID   string    `json:"goalId,omitempty"`
	Status   string    `json:"status,omitempty"`
	Source   string    `json:"source,omitempty"`
	Revision int64     `json:"revision,omitempty"`
}

func localReportSources(packet proactivitydata.Packet, goalsOnly bool) []LocalReportSource {
	p := packet.WithLocalEvidence()
	sources := []LocalReportSource{}
	if !goalsOnly {
		for _, m := range p.Messages {
			if m.Role == "user" {
				sources = append(sources, LocalReportSource{ID: "message:" + m.ID, Text: m.Text, At: m.At})
			}
		}
		if p.UserContext != nil && !p.UserContext.Unavailable && strings.TrimSpace(p.UserContext.Memory) != "" {
			sources = append(sources, LocalReportSource{ID: "memory:" + p.UserContext.Version, Text: p.UserContext.Memory})
		}
		return sources
	}
	for _, g := range p.Goals {
		var at time.Time
		if g.UpdatedAt != nil {
			at = *g.UpdatedAt
		} else if g.CreatedAt != nil {
			at = *g.CreatedAt
		}
		sources = append(sources, LocalReportSource{ID: "goal:" + g.ID, Text: g.Title + "\n" + g.Summary + "\n" + g.Body, At: at, GoalID: g.ID, Status: g.Status, Source: string(g.Source), Revision: g.Revision})
	}
	for _, entry := range p.Progress {
		sources = append(sources, LocalReportSource{ID: "progress:" + entry.GoalID + ":" + entry.ID, Text: entry.Body, At: entry.At, GoalID: entry.GoalID})
	}
	return sources
}

func ValidateLocalFindings(p proactivitydata.Packet, findings []LocalFinding, goalsOnly, attachDates bool) error {
	if len(findings) > 12 {
		return recorderr.ErrInvalid
	}
	sources := map[string]LocalReportSource{}
	for _, source := range localReportSources(p, goalsOnly) {
		if _, exists := sources[source.ID]; exists {
			return recorderr.ErrInvalid
		}
		sources[source.ID] = source
	}
	seen := map[string]bool{}
	for i := range findings {
		f := &findings[i]
		source, ok := sources[f.SourceID]
		key := f.SourceID + "\x00" + f.Quote
		if !ok || seen[key] || !proactivitydata.Text(f.Quote, 2048) || !strings.Contains(source.Text, f.Quote) || !proactivitydata.Text(f.Summary, 1200) || (f.Remaining != "" && !proactivitydata.Text(f.Remaining, 1200)) {
			return recorderr.ErrInvalid
		}
		seen[key] = true
		switch f.Basis {
		case "explicit", "inferred", "unknown":
		default:
			return recorderr.ErrInvalid
		}
		switch f.Standing {
		case "ongoing", "completed", "paused", "abandoned", "unknown":
		case "partial":
			if f.Remaining == "" {
				return recorderr.ErrInvalid
			}
		default:
			return recorderr.ErrInvalid
		}
		if f.IdeaKey != "" {
			valid := false
			if !goalsOnly && strings.HasPrefix(f.SourceID, "message:") {
				for _, idea := range p.IdeaHistory {
					valid = valid || idea.Key == f.IdeaKey && idea.Active && source.At.After(idea.CreatedAt)
				}
			}
			if !valid {
				return recorderr.ErrInvalid
			}
		}
		if attachDates {
			f.SourceAt = source.At
		} else if !f.SourceAt.Equal(source.At) {
			return recorderr.ErrInvalid
		}
	}
	return nil
}

func (r *Service) PrepareProactiveLocal(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, save func() error) error {
	store, ok := r.Store.(proactiveLocalStore)
	if !ok {
		return recorderr.ErrInvalid
	}
	check := func() error { return r.ValidateEvidence(ctx, work, cp.Packet) }
	if err := check(); err != nil {
		return err
	}
	if cp.Packet.LocalResearch == nil {
		cp.Packet.LocalResearch = &proactivitydata.LocalResearch{Version: proactivitydata.LocalResearchVersion, Searches: []proactivitydata.LocalSearch{}}
	}
	if !cp.Packet.LocalResearch.Valid(work.SessionID) {
		return recorderr.ErrInvalid
	}
	if cp.LocalStage == "" {
		var selection struct {
			Queries []proactivitydata.LocalQuery `json:"queries"`
		}
		queryCtx := telemetry.With(ctx, "observation", "local-query")
		if err := r.GenerateJSON(r.Stage(queryCtx, "local-query"), work.Model, ProactiveLocalQueryPrompt(ctx), proactiveLocalQueryInput(cp.Packet), &selection); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		if len(selection.Queries) > proactivitydata.LocalQueryLimit {
			return recorderr.ErrInvalid
		}
		seen := map[string]bool{}
		for _, q := range selection.Queries {
			if !q.Valid() || seen[q.Key()] {
				return recorderr.ErrInvalid
			}
			seen[q.Key()] = true
		}
		cp.LocalQueries = selection.Queries
		cp.LocalStage = "selected"
		if err := save(); err != nil {
			return err
		}
	}
	if cp.LocalStage == "selected" {
		if len(cp.LocalQueries) > proactivitydata.LocalQueryLimit || len(cp.Packet.LocalResearch.Searches) > len(cp.LocalQueries) {
			return recorderr.ErrInvalid
		}
		for i, result := range cp.Packet.LocalResearch.Searches {
			if result.Query != cp.LocalQueries[i] {
				return recorderr.ErrInvalid
			}
		}
		for len(cp.Packet.LocalResearch.Searches) < len(cp.LocalQueries) {
			if err := check(); err != nil {
				return err
			}
			query := cp.LocalQueries[len(cp.Packet.LocalResearch.Searches)]
			result, err := store.SearchProactiveLocal(ctx, work, cp.Packet, query)
			if err != nil {
				return err
			}
			if result.Query != query {
				return recorderr.ErrInvalid
			}
			cp.Packet.LocalResearch.Searches = append(cp.Packet.LocalResearch.Searches, result)
			if !cp.Packet.LocalResearch.Valid(work.SessionID) {
				return recorderr.ErrInvalid
			}
			if err = check(); err != nil {
				return err
			}
			if err = save(); err != nil {
				return err
			}
		}
		cp.LocalStage = "retrieved"
		cp.LocalReports = &localReports{User: []LocalFinding{}, Goals: []LocalFinding{}}
		if err := save(); err != nil {
			return err
		}
	}
	if cp.LocalReports == nil {
		return recorderr.ErrInvalid
	}
	for _, phase := range []struct {
		before, after, prompt string
		goals                 bool
	}{
		{"retrieved", "user_reported", ProactiveLocalUserPrompt(ctx), false},
		{"user_reported", "complete", ProactiveLocalGoalPrompt(ctx), true},
	} {
		if cp.LocalStage != phase.before {
			continue
		}
		if err := check(); err != nil {
			return err
		}
		var report struct {
			Findings []LocalFinding `json:"findings"`
		}
		sources := localReportSources(cp.Packet, phase.goals)
		if len(sources) > 0 {
			input := struct {
				ObservedAt time.Time                     `json:"observedAt"`
				Sources    []LocalReportSource           `json:"sources"`
				Ideas      []proactivitydata.IdeaHistory `json:"existingIdeas,omitempty"`
			}{ObservedAt: cp.Packet.ObservedAt, Sources: sources}
			if !phase.goals {
				input.Ideas = proactivity.ModelPacket(cp.Packet).IdeaHistory
			}
			stage := "local-user"
			if phase.goals {
				stage = "local-goals"
			}
			reportCtx := telemetry.With(ctx, "observation", stage, "sources", len(sources))
			if err := r.GenerateJSON(r.Stage(reportCtx, stage), work.Model, phase.prompt, input, &report); err != nil {
				return err
			}
		}
		if err := check(); err != nil {
			return err
		}
		if err := ValidateLocalFindings(cp.Packet, report.Findings, phase.goals, true); err != nil {
			return err
		}
		if phase.goals {
			cp.LocalReports.Goals = report.Findings
		} else {
			cp.LocalReports.User = report.Findings
		}
		cp.LocalStage = phase.after
		if err := save(); err != nil {
			return err
		}
	}
	if cp.LocalStage != "complete" {
		return fmt.Errorf("%w: incomplete local research", recorderr.ErrInvalid)
	}
	if err := ValidateLocalFindings(cp.Packet, cp.LocalReports.User, false, false); err != nil {
		return err
	}
	if err := ValidateLocalFindings(cp.Packet, cp.LocalReports.Goals, true, false); err != nil {
		return err
	}
	return check()
}

// Query selection consumes only user-owned local material, not connector
// excerpts, capability instructions or draft opportunities.
func proactiveLocalQueryInput(p proactivitydata.Packet) any {
	clean := proactivity.ModelPacket(p)
	return struct {
		ObservedAt time.Time                     `json:"observedAt"`
		User       []LocalReportSource           `json:"userSources"`
		Goals      []LocalReportSource           `json:"goalSources"`
		Ideas      []proactivitydata.IdeaHistory `json:"existingIdeas"`
	}{p.ObservedAt, localReportSources(p, false), localReportSources(p, true), clean.IdeaHistory}
}
