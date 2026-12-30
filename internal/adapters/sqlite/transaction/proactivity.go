package transaction

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Explicit and scheduled research is scoped to local user context. Protected
// connector observations are admitted only by the authorized connector pipeline.
func ScopedResearchPacket(ctx context.Context, tx *common.Tx, sessionID string, at time.Time) (proactivitydata.Packet, error) {
	p, err := BackgroundPacket(ctx, tx, sessionID, at, false)
	if err != nil {
		return p, err
	}
	p.Signature = proactivitydata.Digest(struct {
		Core  string
		Local *proactivitydata.LocalResearch
	}{p.Signature, p.LocalResearch})
	return p, nil
}

func BackgroundPacket(ctx context.Context, tx *common.Tx, sessionID string, at time.Time, includeConnectors bool, admitted ...[]proactivitydata.ConnectorSource) (proactivitydata.Packet, error) {
	p := proactivitydata.Packet{SessionID: sessionID, ObservedAt: at.UTC()}
	p.LocalResearch = &proactivitydata.LocalResearch{Version: proactivitydata.LocalResearchVersion, Searches: []proactivitydata.LocalSearch{}}
	p.UserContext = common.TransactionContext(tx)
	p.Capabilities = tx.Rules.Ideas.Capabilities()
	if includeConnectors {
		var err error
		p.ConnectorDefinitions, err = common.TransactionDefinitions(ctx, tx)
		if err != nil {
			return p, err
		}
		var settings workdata.Settings
		if err := tx.QueryRowContext(ctx, `SELECT settings_json,research_generation,coalesce((SELECT max(event_seq) FROM active_session_events WHERE session_id=?1),0) FROM active_session_settings WHERE session_id=?1`, sessionID).Scan(common.JsonInto(&settings), &p.ResearchEpoch, &p.MessageThrough); err != nil {
			return p, err
		}
		p.FollowupGuidance = settings.Guidance
		if settings.QuietFrom != "" {
			p.QuietFrom, p.QuietTo, p.QuietTimeZone = settings.QuietFrom, settings.QuietTo, settings.TimeZone
		}
		zone, err := ReadUserTimeZone(tx.QueryRowContext(ctx, UserTimeZoneQuery))
		if err != nil {
			return p, err
		}
		location, err := time.LoadLocation(zone.TimeZone)
		if err != nil {
			return p, err
		}
		p.LocalTime, p.TimeZone = at.In(location).Format(time.RFC3339), zone.TimeZone
		p.Apps, err = observationApps(ctx, tx)
		if err != nil {
			return p, err
		}
		var sourceErr error
		p.ConnectorSources, sourceErr = ReadConnectorResearchSources(ctx, tx, sessionID, common.TransactionResearchPlans(tx), at)
		if sourceErr != nil {
			return p, sourceErr
		}
	}
	if len(admitted) > 0 {
		p.ConnectorSources = append([]proactivitydata.ConnectorSource{}, admitted[0]...)
	}

	rows, err := tx.QueryContext(ctx, `SELECT m.message_id,m.role,COALESCE(m.body,''),m.created_at
 FROM active_session_events se JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE se.session_id=?1 AND e.visibility='visible' AND m.role IN ('user','assistant') AND `+common.MessageNotForgotten+`
 ORDER BY m.event_seq DESC LIMIT 60`, sessionID)
	if err != nil {
		return p, err
	}
	p.Messages, err = common.CollectRows(rows, func(row common.Scanner) (proactivitydata.Message, error) {
		var v proactivitydata.Message
		err := row.Scan(&v.ID, &v.Role, &v.Text, common.TimeInto(&v.At))
		return v, err
	})
	if err != nil {
		return p, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT `+GoalColumns+` FROM active_goals WHERE session_id=?1 ORDER BY updated_at DESC NULLS LAST,goal_id LIMIT 40`, sessionID)
	if err != nil {
		return p, err
	}
	p.Goals, err = common.CollectRows(rows, func(row common.Scanner) (goalsdata.Goal, error) { return ScanGoal(row) })
	if err != nil {
		return p, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT goal_id,entry_id,body,created_at FROM active_goal_entries WHERE session_id=?1 ORDER BY created_at DESC,entry_id LIMIT 60`, sessionID)
	if err != nil {
		return p, err
	}
	p.Progress, err = common.CollectRows(rows, func(row common.Scanner) (proactivitydata.GoalProgress, error) {
		var v proactivitydata.GoalProgress
		err := row.Scan(&v.GoalID, &v.ID, &v.Body, common.TimeInto(&v.At))
		return v, err
	})
	if err != nil {
		return p, err
	}

	if includeConnectors {
		err := tx.QueryRowContext(ctx, `SELECT json_group_object(idea_id,feedback) FROM (
			SELECT idea_id,feedback FROM idea_preferences
			WHERE (owner_session_id=?1 OR owner_session_id IS NULL) AND feedback<>''
			ORDER BY updated_at DESC,idea_id LIMIT 100)`, sessionID).Scan(common.JsonInto(&p.IdeaFeedback))
		if err != nil {
			return p, err
		}
	}
	if includeConnectors {
		p.Trigger, err = common.ObservationTrigger(ctx, tx, p.SessionID, nil, common.TransactionMetadata(tx).MemoryDigest, p.IdeaFeedback)
		if err != nil {
			return p, err
		}
		if len(p.Apps) > 0 {
			p.Trigger.Apps = proactivitydata.Digest(p.Apps)
		}
	}
	// Delivery reviews are tied to the complete current context.
	tx.Rules.Proactivity.PrepareContext(&p)
	rows, err = tx.QueryContext(ctx, `SELECT opportunity_id,status,CASE WHEN status='delivered' THEN actual_delivered_text ELSE draft END,
 CASE WHEN status='delivered' THEN '' ELSE reason END,created_at,connector_sources_json,capability_research_json,local_research_json,
 coalesce(evidence_json->>'reviewReason',''),evidence_json->'evidenceApps',
 coalesce((SELECT t.decision_json->>'reason' FROM proactivity_delivery_turns t WHERE t.delivery_id=p.delivery_id AND t.status='suppressed' AND t.packet_json->>'workId'=p.work_id),''),
 delivered_at,
 status<>'delivered' OR EXISTS(SELECT 1 FROM active_session_events se JOIN active_messages m USING(event_seq)
 WHERE se.session_id=p.session_id AND m.role='assistant' AND m.body=p.actual_delivered_text AND m.created_at=p.delivered_at AND `+common.MessageNotForgotten+`)
 FROM proactivity_opportunities p WHERE session_id=?1 ORDER BY created_at DESC LIMIT 64`, sessionID)
	if err != nil {
		return p, err
	}
	checks := historyChecks{tx, sessionID, at}
	history, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.PriorRecord, error) {
		var r proactivitydata.PriorRecord
		item := &r.Item
		var refs []proactivitydata.AppCitation
		err := row.Scan(&item.Key, &item.State, &item.Text, &item.Reason, common.TimeInto(&item.At), common.JsonInto(&r.Connectors), common.JsonInto(&r.Capability), common.JsonInto(&r.Local), &item.ReviewReason, common.JsonInto(&refs), &item.DeliveryReason, common.NullableTimeInto(&item.DeliveredAt), &r.Visible)
		if item.State != "delivered" {
			r.Visible = r.Visible && p.AppCitationsValid(refs)
		}
		return r, err
	})
	if err != nil {
		return p, err
	}
	if includeConnectors {
		var lastUser time.Time
		if err = tx.QueryRowContext(ctx, `SELECT (SELECT created_at FROM active_messages WHERE event_seq=?1), (SELECT max(delivered_at) FROM proactivity_opportunities WHERE session_id=?2 AND status='delivered')`, p.Trigger.UserSeq, sessionID).Scan(common.TimeInto(&lastUser), common.NullableTimeInto(&p.LastDeliveredAt)); err != nil {
			return p, err
		}
		for i := range history {
			item := &history[i].Item
			if item.DeliveredAt != nil {
				spoke := lastUser.After(*item.DeliveredAt)
				item.UserSpokeAfter = &spoke
			}
		}
	}
	if err = tx.Rules.Proactivity.ProjectHistory(ctx, &p, checks, history); err != nil {
		return p, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT i.idea_key,i.summary_json,i.is_active,EXISTS(SELECT 1 FROM active_idea_executions x WHERE x.idea_id=i.idea_id),i.created_at,i.public_sources_json,i.connector_sources_json,i.capability_research_json,`+EffectiveIdeaLocal+` FROM active_ideas i WHERE i.owner_session_id=?1 ORDER BY i.created_at DESC,i.idea_id LIMIT 100`, sessionID)
	if err != nil {
		return p, err
	}
	ideahistory, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.IdeaHistoryRecord, error) {
		var r proactivitydata.IdeaHistoryRecord
		item := &r.Item
		err := row.Scan(&item.Key, common.JsonInto(&item.Summary), &item.Active, &item.Activated, common.TimeInto(&item.CreatedAt), common.JsonInto(&r.Public), common.JsonInto(&r.Connectors), common.JsonInto(&r.Capability), common.JsonInto(&r.Local))
		return r, err
	})
	if err != nil {
		return p, err
	}
	if err = tx.Rules.Proactivity.ProjectIdeaHistory(ctx, &p, checks, ideahistory); err != nil {
		return p, err
	}
	// Include actual outbox outcomes, not just the new autonomous pipeline.
	rows, err = tx.QueryContext(ctx, `SELECT delivery_id,status,COALESCE(payload_json->>'text',''),COALESCE(last_error,''),
   (strftime('%Y-%m-%d %H:%M:%f',updated_at,'unixepoch') || '000000+00:00') FROM deliveries d WHERE payload_json->>'sessionId'=?1
   AND NOT EXISTS(SELECT 1 FROM proactivity_opportunities p WHERE p.delivery_id=d.delivery_id)
   ORDER BY updated_at DESC,delivery_id LIMIT 40`, sessionID)
	if err != nil {
		return p, err
	}
	prior, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.Prior, error) {
		var v proactivitydata.Prior
		err := row.Scan(&v.Key, &v.State, &v.Text, &v.Reason, common.TimeInto(&v.At))
		return v, err
	})
	if err != nil {
		return p, err
	}
	p.History = append(p.History, prior...)

	tx.Rules.Proactivity.IncludeIdeas(&p, tx.Rules.Ideas.List())
	return p, nil
}

type historyChecks struct {
	tx  *common.Tx
	sid string
	at  time.Time
}

func (h historyChecks) Local(ctx context.Context, r *proactivitydata.LocalResearch) error {
	return LocalResearchCurrent(ctx, h.tx, h.sid, r)
}

func (h historyChecks) Skills(ctx context.Context, r *proactivitydata.CapabilityResearch) error {
	return TransactionCapabilityResearchCurrent(ctx, h.tx, h.sid, r)
}

func (h historyChecks) Changed(ctx context.Context, r *proactivitydata.LocalResearch) (bool, error) {
	_, changed, err := MaintenanceSources(ctx, h.tx, h.sid, r)
	return changed, err
}

func (h historyChecks) Connectors(ctx context.Context, r []proactivitydata.ConnectorSource) (bool, error) {
	return ConnectorResearchSourcesCurrent(ctx, h.tx, h.sid, common.TransactionResearchPlans(h.tx), r, h.at)
}
