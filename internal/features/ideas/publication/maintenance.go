package publication

import (
	"context"
	"errors"
	"sync"
	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *Service) LoadIdeaMaintenanceV2(ctx context.Context, w workdata.Work, p proactivitydata.Packet, retired []proactivitydata.IdeaRetirement) (proactivitydata.IdeaMaintenanceAdmission, error) {
	return s.checkIdeaMaintenanceV2(ctx, w, p, nil, nil, retired, "load", true)
}

func (s *Service) CheckIdeaMaintenanceV2(ctx context.Context, w workdata.Work, p proactivitydata.Packet, candidates []proactivitydata.IdeaMaintenanceCandidate, excluded []proactivitydata.IdeaMaintenanceExclusion, retired []proactivitydata.IdeaRetirement, stage string) (proactivitydata.IdeaMaintenanceAdmission, error) {
	return s.checkIdeaMaintenanceV2(ctx, w, p, candidates, excluded, retired, stage, false)
}

func (s *Service) checkIdeaMaintenanceV2(ctx context.Context, w workdata.Work, p proactivitydata.Packet, candidates []proactivitydata.IdeaMaintenanceCandidate, excluded []proactivitydata.IdeaMaintenanceExclusion, retired []proactivitydata.IdeaRetirement, stage string, initial bool) (proactivitydata.IdeaMaintenanceAdmission, error) {
	out := proactivitydata.IdeaMaintenanceAdmission{Candidates: candidates, Exclusions: append([]proactivitydata.IdeaMaintenanceExclusion(nil), excluded...)}
	if !proactivitydata.MaintenanceExclusionsValid(candidates, excluded) {
		return out, recorderr.ErrInvalid
	}
	ctx, err := s.FreshConnectorResearch(ctx, p.ConnectorSources)
	if err != nil {
		return out, err
	}
	err = s.ReadMaintenance(ctx, w, p, retired, &out, initial)
	if err != nil {
		return out, err
	}
	// Maintenance input only contains existing cards and local messages.
	// Validate those cards' own sources, independent of new suggestions.
	ctx, out.Exclusions, err = s.FreshMaintenancePublicV2(ctx, p.SessionID, out.Candidates, out.Exclusions, stage)
	if err != nil {
		return out, err
	}
	err = s.RecheckMaintenance(ctx, w, p, retired, &out, stage)
	return out, err
}

// All source records are read before outbound I/O, without holding the writer
// lock. At most two reads run concurrently. Fair per-page shares of the total
// 15s budget prevent a slow first card from consuming later cards' whole turn.
// The cache exists only for this call, including failed observations.
func (s *Service) FreshMaintenancePublicV2(ctx context.Context, session string, candidates []proactivitydata.IdeaMaintenanceCandidate, excluded []proactivitydata.IdeaMaintenanceExclusion, stage string) (context.Context, []proactivitydata.IdeaMaintenanceExclusion, error) {
	if session == "" || len(candidates) > proactivitydata.IdeaMaintenanceLimit || !proactivitydata.MaintenanceExclusionsValid(candidates, excluded) {
		return ctx, excluded, recorderr.ErrInvalid
	}
	sources := make(map[string][]proactivitydata.PublicSource, len(candidates))
	urls := []string{}
	seen := map[string]bool{}
	for _, c := range candidates {
		values, err := s.MaintenanceSources(ctx, c.IdeaID, session)
		if err != nil {
			return ctx, excluded, err
		}
		if proactivitydata.Digest(values) != c.PublicSourcesDigest {
			return ctx, excluded, recorderr.ErrConflict
		}
		if !proactivitydata.MaintenancePublicStructureValid(values) {
			return ctx, excluded, recorderr.ErrInvalid
		}
		sources[c.IdeaID] = values
		if proactivitydata.MaintenanceExcluded(excluded, c.IdeaID) {
			continue
		}
		if !proactivitydata.SourcesCurrent(values, time.Now()) {
			excluded = append(excluded, proactivitydata.MaintenanceExclusion(c, "public_expired", stage))
			continue
		}
		for _, source := range values {
			if !seen[source.Page.URL] {
				u := source.Page.URL
				seen[u] = true
				urls = append(urls, u)
			}
		}
	}
	s.mu.RLock()
	reader := s.reader
	s.mu.RUnlock()
	if reader == nil {
		reader = func(context.Context, string) (publicwebcontract.Page, error) {
			return publicwebcontract.Page{}, recorderr.ErrInvalid
		}
	}
	type observed struct {
		page publicwebcontract.Page
		at   time.Time
		err  error
	}
	observations := map[string]observed{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	budget, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	share := 15 * time.Second / time.Duration(max(1, (len(urls)+1)/2))
	share = min(share, 5*time.Second)
	jobs := make(chan string)
	for i := 0; i < min(2, len(urls)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range jobs {
				call, stop := context.WithTimeout(budget, share)
				var page publicwebcontract.Page
				err := call.Err()
				if err == nil {
					page, err = reader(call, u)
				}
				if err == nil {
					err = call.Err()
				}
				stop()
				mu.Lock()
				observations[u] = observed{page, time.Now(), err}
				mu.Unlock()
			}
		}()
	}
	for _, u := range urls {
		select {
		case jobs <- u:
		case <-budget.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return ctx, excluded, err
	}
	proofs := map[string]proactivitydata.PublicResearchProof{}
	prior, _ := ctx.Value(proactivitydata.PublicResearchProofKey{}).(map[string]proactivitydata.PublicResearchProof)
	for k, v := range prior {
		proofs[k] = v
	}
	for _, c := range candidates {
		if proactivitydata.MaintenanceExcluded(excluded, c.IdeaID) {
			continue
		}
		reason := ""
		for _, source := range sources[c.IdeaID] {
			if !source.Valid(time.Now()) {
				reason = "public_expired"
				break
			}
			o, ok := observations[source.Page.URL]
			if !ok || errors.Is(o.err, context.DeadlineExceeded) {
				reason = "public_timeout"
				break
			}
			if o.err != nil || !o.page.Valid() {
				reason = "public_unavailable"
				break
			}
			if !source.Matches(o.page) {
				reason = "public_changed"
				break
			}
			proofs[proactivitydata.PublicProofID(session, source)] = proactivitydata.PublicResearchProof{Session: session, Source: proactivitydata.Digest(source), At: o.at}
		}
		if reason != "" {
			excluded = append(excluded, proactivitydata.MaintenanceExclusion(c, reason, stage))
		}
	}
	return context.WithValue(ctx, proactivitydata.PublicResearchProofKey{}, proofs), excluded, nil
}
