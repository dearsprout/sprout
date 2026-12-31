package ideas

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const ownedIdeaFrom = ` FROM active_ideas i
	JOIN active_session_settings p ON p.session_id=i.owner_session_id
	JOIN active_sessions s ON s.session_id=i.owner_session_id
	WHERE p.is_primary AND s.archived_at IS NULL AND i.is_active
 AND (i.detail_json->>'expiresAt' IS NULL OR julianday(i.detail_json->>'expiresAt')>julianday('now'))`

// IdeaIconNames reads only display metadata. Replaying a chat must not open
// an idea or refresh any of its external sources.
func (s *IdeasStore) IdeaIconNames(ctx context.Context, ids []string) (map[string]string, error) {
	var names map[string]string
	err := s.Pool.QueryRowContext(ctx, `SELECT json_group_object(i.idea_id, i.detail_json->>'icon')`+ownedIdeaFrom+`
		AND i.idea_id IN (SELECT value FROM json_each(?1))`, common.JsonArray(ids)).Scan(common.JsonInto(&names))
	if err != nil {
		return nil, err
	}
	for _, item := range s.Rules.Ideas.List() {
		if slices.Contains(ids, item.ID) {
			names[item.ID] = item.Icon
		}
	}
	return names, nil
}

func PersonalizedIdeaID(sessionID, key string) string {
	digest := sha256.Sum256([]byte(sessionID + "\x00" + key))
	return "idea-" + hex.EncodeToString(digest[:])
}

// applyProactiveIdeas runs inside the preparing transaction. Empty results keep
// existing cards, and repeated keys never replace an already published promise.
func ApplyProactiveIdeas(ctx context.Context, tx *common.Tx, sessionID string, proposals []ideasdata.Proposal, at time.Time, research ...*proactivitydata.Research) error {
	p := proactivitydata.Packet{SessionID: sessionID}
	if len(research) > 0 {
		p.Research = research[0]
	}
	return ApplyProactiveIdeasWithConnectors(ctx, tx, sessionID, proposals, at, p)
}

func ApplyProactiveIdeasWithConnectors(ctx context.Context, tx *common.Tx, sessionID string, proposals []ideasdata.Proposal, at time.Time, packet proactivitydata.Packet) error {
	if err := tx.Rules.Ideas.ValidateProposals(proposals); err != nil {
		return err
	}
	if len(proposals) == 0 {
		return nil
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT p.session_id FROM active_session_settings p
		JOIN active_sessions s USING(session_id)
		WHERE p.session_id=?1 AND p.is_primary AND s.archived_at IS NULL `, sessionID).Scan(&owner); err != nil {
		return transaction.Missing(err)
	}
	for _, proposal := range proposals {
		sources, err := packet.Research.Sources(proposal.EvidenceSourceIDs, at)
		if err != nil {
			return err
		}
		if !proactivitydata.PublicResearchProven(ctx, sessionID, sources) {
			return recorderr.ErrConflict
		}
		connectorSources, err := packet.ConnectorEvidence(proposal.EvidenceConnectorIDs, at)
		if err != nil {
			return err
		}
		// Protect derived content even when the model omitted source citations.
		connectorSources = append([]proactivitydata.ConnectorSource{}, packet.ConnectorSources...)
		if !proactivitydata.ConnectorResearchProven(ctx, connectorSources) {
			return recorderr.ErrInvalid
		}
		current, err := transaction.ConnectorResearchSourcesCurrent(ctx, tx, sessionID, common.TransactionResearchPlans(tx), connectorSources, at)
		if err != nil {
			return err
		}
		if !current {
			return recorderr.ErrConflict
		}
		if err := transaction.LocalResearchCurrent(ctx, tx, sessionID, packet.LocalResearch); err != nil {
			return err
		}
		if err := transaction.TransactionCapabilityResearchCurrent(ctx, tx, sessionID, packet.CapabilityResearch); err != nil {
			return err
		}
		if proposal.Review != nil {
			if err := tx.Rules.Ideas.CheckReview(ctx, proposal); err != nil {
				return err
			}
		}
		if _, err := tx.Rules.Ideas.PrepareBuild(ctx, proposal.Detail, proposal.Sections, proposal.Build, ideasdata.ExecuteInput{Mode: ideasdata.Full}); err != nil {
			return err
		}
		detail := proposal.Detail
		if detail.ExpiresAt != nil && !detail.ExpiresAt.After(at) {
			continue
		}
		// Keep calendar provenance distinct from quoted memory, even for a scene without messages.
		evidence := proposal.EvidenceContext
		if proposal.SceneDate != "" && evidence == nil {
			local, err := time.Parse(time.RFC3339, packet.LocalTime)
			if err != nil || local.Format(time.DateOnly) != proposal.SceneDate || detail.ExpiresAt == nil {
				return recorderr.ErrInvalid
			}
			evidence = &ideasdata.ContextEvidence{SceneDate: proposal.SceneDate, Version: proactivitydata.Digest(packet.LocalTime), Quote: packet.LocalTime}
		}
		detail.ID = PersonalizedIdeaID(owner, proposal.Key)
		// Store the icon only in the detail. Catalog queries project it into the summary.
		card := detail.Summary
		card.Icon = ""
		summary, err := json.Marshal(card)
		if err != nil {
			return err
		}
		detail.Icon = tx.Rules.Ideas.ResolveIcon(detail.Summary)
		raw, err := json.Marshal(detail)
		if err != nil {
			return err
		}
		sectionContent := proposal.Sections
		if sectionContent == nil {
			sectionContent = map[string]string{}
		}
		sections, err := json.Marshal(sectionContent)
		if err != nil {
			return err
		}
		messageIDs := proposal.EvidenceMessageIDs
		if messageIDs == nil {
			messageIDs = []string{}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO ideas
			(idea_id,owner_session_id,idea_key,summary_json,detail_json,sections_json,source_refs_json,created_at,build_spec_json,source_context_json,public_sources_json,connector_sources_json,capability_research_json,authoring_review_json,local_research_json)
			VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15) ON CONFLICT(owner_session_id,idea_key) DO NOTHING`,
			detail.ID, owner, proposal.Key, string(summary), string(raw), string(sections), common.JsonBind(messageIDs), common.TimeBind(at.UTC()), common.JsonBind(proposal.Build), common.JsonBind(evidence), common.JsonBind(sources), common.JsonBind(connectorSources), common.JsonBind(packet.CapabilityResearch), common.JsonBind(proposal.Review), common.JsonBind(packet.LocalResearch)); err != nil {
			return err
		}
	}
	return nil
}

func (s *IdeasStore) CatalogEntries(ctx context.Context) ([]proactivitydata.CatalogEntry, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT i.owner_session_id,
        json_set(i.summary_json,'$.icon',json_extract(i.detail_json,'$.icon')),i.source_refs_json,i.public_sources_json,i.connector_sources_json,i.capability_research_json,`+transaction.EffectiveIdeaLocal+ownedIdeaFrom+` AND i.idea_id NOT IN (`+suppressedIdeas+`) ORDER BY i.created_at DESC,i.idea_id`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (proactivitydata.CatalogEntry, error) {
		var e proactivitydata.CatalogEntry
		err := row.Scan(&e.SessionID, common.JsonInto(&e.Item), common.JsonInto(&e.Refs), common.JsonInto(&e.Sources), common.JsonInto(&e.ConnectorSources), common.JsonInto(&e.Research), common.JsonInto(&e.Local))
		return e, err
	})
}

func (s *IdeasStore) CatalogLocal(checkCtx context.Context, items []proactivitydata.CatalogEntry) (map[string]bool, error) {
	locallyCurrent := map[string]bool{}
	err := s.Transaction(checkCtx, &sql.TxOptions{ReadOnly: true}, func(tx *common.Tx) error {
		tx = LocalSnapshotTransaction(tx)
		for _, e := range items {
			checkErr := transaction.LocalResearchCurrent(checkCtx, tx, e.SessionID, e.Local)
			if checkErr != nil && !errors.Is(checkErr, recorderr.ErrConflict) && !errors.Is(checkErr, recorderr.ErrInvalid) {
				return checkErr
			}
			locallyCurrent[e.Item.ID] = checkErr == nil
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return locallyCurrent, nil
}

func (s *IdeasStore) CatalogPreferences(ctx context.Context, sources map[string][]string) (map[string]bool, map[string]string, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT f.idea_id,f.feedback,f.decision='dismissed' OR f.feedback='feedback_down',COALESCE(i.source_refs_json,'[]')
		FROM idea_preferences f LEFT JOIN active_ideas i
		ON i.idea_id=f.idea_id AND i.owner_session_id=f.owner_session_id
		WHERE f.owner_session_id IS NULL OR f.owner_session_id IN (
			SELECT p.session_id FROM active_session_settings p JOIN active_sessions a USING(session_id)
			WHERE p.is_primary AND a.archived_at IS NULL)`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	suppressed := make(map[string]bool)
	votes := make(map[string]string)
	for rows.Next() {
		var id, vote string
		var hidden bool
		var refs []string
		if err := rows.Scan(&id, &vote, &hidden, common.JsonInto(&refs)); err != nil {
			return nil, nil, err
		}
		suppressed[id] = hidden
		if vote != "" && len(refs) > 0 {
			votes[id], sources[id] = vote, refs
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return suppressed, votes, nil
}

func (s *IdeasStore) OwnedIdea(ctx context.Context, id string) (ideasdata.Detail, proactivitydata.CatalogEntry, error) {
	var detail ideasdata.Detail
	var owner string
	var research *proactivitydata.CapabilityResearch
	var local *proactivitydata.LocalResearch
	var sources []proactivitydata.PublicSource
	var connectorSources []proactivitydata.ConnectorSource
	err := s.Pool.QueryRowContext(ctx, `SELECT i.owner_session_id,i.detail_json,i.public_sources_json,i.connector_sources_json,i.capability_research_json,`+transaction.EffectiveIdeaLocal+ownedIdeaFrom+` AND i.idea_id=?1`, id).Scan(&owner, common.JsonInto(&detail), common.JsonInto(&sources), common.JsonInto(&connectorSources), common.JsonInto(&research), common.JsonInto(&local))
	return detail, proactivitydata.CatalogEntry{SessionID: owner, Research: research, Local: local, Sources: sources, ConnectorSources: connectorSources}, transaction.Missing(err)
}

func buildOwnedIdea(ctx context.Context, tx *common.Tx, id string, input ideasdata.ExecuteInput) (ideasdata.Plan, error) {
	if _, err := tx.Rules.Ideas.Get(id); err == nil {
		return tx.Rules.Ideas.Build(id, input)
	}
	var detail ideasdata.Detail
	var owner, key string
	var research *proactivitydata.CapabilityResearch
	var local *proactivitydata.LocalResearch
	var review *ideasdata.Assessment
	var sections map[string]string
	var build *ideasdata.BuildSpec
	var sources []proactivitydata.PublicSource
	var connectorSources []proactivitydata.ConnectorSource
	if err := tx.QueryRowContext(ctx, `SELECT i.owner_session_id,i.idea_key,i.detail_json,i.sections_json,i.build_spec_json,i.public_sources_json,i.connector_sources_json,i.capability_research_json,i.authoring_review_json,`+transaction.EffectiveIdeaLocal+ownedIdeaFrom+` AND i.idea_id=?1
		`, id).Scan(&owner, &key, common.JsonInto(&detail), common.JsonInto(&sections), common.JsonInto(&build), common.JsonInto(&sources), common.JsonInto(&connectorSources), common.JsonInto(&research), common.JsonInto(&review), common.JsonInto(&local)); err != nil {
		return ideasdata.Plan{}, transaction.Missing(err)
	}
	if err := transaction.LocalResearchCurrent(ctx, tx, owner, local); err != nil {
		return ideasdata.Plan{}, recorderr.ErrNotFound
	}
	if err := transaction.TransactionCapabilityResearchCurrent(ctx, tx, owner, research); err != nil {
		return ideasdata.Plan{}, recorderr.ErrNotFound
	}
	if !proactivitydata.SourcesCurrent(sources, time.Now()) || !proactivitydata.PublicResearchProven(ctx, owner, sources) {
		return ideasdata.Plan{}, recorderr.ErrNotFound
	}
	if !proactivitydata.ConnectorResearchProven(ctx, connectorSources) {
		return ideasdata.Plan{}, recorderr.ErrNotFound
	}
	current, err := transaction.ConnectorResearchSourcesCurrent(ctx, tx, connectorOwner(connectorSources), common.TransactionResearchPlans(tx), connectorSources, time.Now())
	if err != nil {
		return ideasdata.Plan{}, err
	}
	if !current {
		return ideasdata.Plan{}, recorderr.ErrNotFound
	}
	// A side chat may activate the current primary's card, but a app or an
	// archived conversation cannot initiate a personalized activation.
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_session_settings p JOIN active_sessions s USING(session_id)
		WHERE p.session_id=?1 AND s.archived_at IS NULL AND (p.is_primary OR p.kind='side_chat'))`, input.SessionID).Scan(&allowed); err != nil {
		return ideasdata.Plan{}, err
	}
	if !allowed {
		return ideasdata.Plan{}, recorderr.ErrNotFound
	}
	if review != nil {
		authored := detail
		authored.ID = ""
		proposal := ideasdata.Proposal{Key: key, Detail: authored, Sections: sections, Build: build, Review: review}
		if err := tx.Rules.Ideas.CheckReview(ctx, proposal); err != nil {
			return ideasdata.Plan{}, err
		}
	}
	plan, err := tx.Rules.Ideas.PrepareBuild(ctx, detail, sections, build, input)
	plan.Review = review
	return plan, err
}
