package observer

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"time"
)

// Only the chosen public topic leaves the observer. Completed topics are durable.
func (r *Service) researchTopics(ctx context.Context, model string, cp *ProactiveCheckpoint, save func() error, pick proactiveResearchPick) error {
	if cp.Packet.Research == nil {
		if r.Search == nil {
			cp.ResearchStatus = "unavailable"
			return nil
		}
		ids, err := pick(ctx)
		if err != nil {
			return err
		}
		if len(ids) > 3 {
			return recorderr.ErrInvalid
		}
		research := &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{}}
		seen := map[string]bool{}
		for _, id := range ids {
			query := proactivitydata.PublicQuery(id)
			if query == "" || seen[id] {
				return recorderr.ErrInvalid
			}
			seen[id] = true
			research.Topics = append(research.Topics, proactivitydata.ResearchTopic{ID: id, QueryDigest: proactivitydata.Digest(query), Status: "pending"})
		}
		cp.Packet.Research = research
		cp.ResearchStatus = "selected"
		if err := save(); err != nil {
			return err
		}
	}
	if !cp.Packet.Research.Valid() || cp.Packet.Research.Version != proactivitydata.ResearchVersion {
		return recorderr.ErrInvalid
	}
	for i := range cp.Packet.Research.Topics {
		topic := &cp.Packet.Research.Topics[i]
		if topic.Status != "pending" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := r.readTopic(ctx, model, topic); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := save(); err != nil {
			return err
		}
	}
	cp.ResearchStatus = "complete"
	return nil
}

type publicMaterial map[string]any

func (r *Service) readTopic(ctx context.Context, model string, t *proactivitydata.ResearchTopic) error {
	t.Status, t.Reason = "unavailable", "provider_unsupported"
	defer func() {
		if t.FinishedAt.IsZero() {
			t.FinishedAt = time.Now().UTC()
		}
	}()
	if r.Search == nil {
		return nil
	}
	query := proactivitydata.PublicQuery(t.ID)
	hits, err := r.Search.Search(ctx, web.Query{Query: query, Limit: 3, TimeSensitivity: "recent_14d"})
	if err != nil {
		t.Status, t.Reason = "failed", "provider_error"
		return nil
	}
	t.Status, t.Reason = "empty", "no_results"
	if r.Reader == nil {
		if len(hits.Results) > 0 {
			t.Status, t.Reason = "unavailable", "sources_unreadable"
		}
		return nil
	}
	pages := web.Pages{Reader: r.Reader}
	seen := map[string]bool{}
	var material []web.View
	var originals []publicweb.Page
	for _, h := range hits.Results {
		if len(originals) >= 3 || ctx.Err() != nil {
			break
		}
		pages.URLs = append(pages.URLs, h.URL)
		u, e := pages.Resolve(web.SourceID(h.URL), 0)
		if e != nil {
			continue
		}
		doc, e := r.Reader(ctx, u)
		if e != nil || !doc.Valid() || doc.URL != u || seen[doc.FinalURL] {
			continue
		}
		view, e := web.Window(doc, "", 0)
		if e != nil {
			continue
		}
		seen[doc.FinalURL] = true
		originals = append(originals, doc)
		material = append(material, view)
	}
	if len(material) == 0 {
		if len(hits.Results) > 0 {
			t.Status, t.Reason = "unavailable", "sources_unreadable"
		}
		return nil
	}
	var result struct {
		Notes []struct {
			Index   int    `json:"index"`
			Summary string `json:"summary"`
		} `json:"notes"`
	}
	err = r.BoundedJSON(r.Stage(ctx, "public-summary"), model, promptdata.Resolve(ctx, "proactivity/public-summary"), publicMaterial{"topic": query, "pages": material}, &result, 90*time.Second)
	if retry.TerminalReason(err) != "" {
		return err
	}
	if err != nil || result.Notes == nil {
		t.Status, t.Reason = "failed", "summary_error"
		return nil
	}
	t.Reason = "no_findings"
	t.FinishedAt = time.Now().UTC()
	used := map[int]bool{}
	for _, note := range result.Notes {
		if note.Index < 0 || note.Index >= len(originals) || used[note.Index] {
			continue
		}
		source := proactivity.NewPublicSource(t.ID, originals[note.Index], note.Summary, t.FinishedAt)
		if source.Valid(t.FinishedAt) {
			used[note.Index] = true
			t.Sources = append(t.Sources, source)
			t.Status, t.Reason = "success", ""
		}
	}
	return nil
}
