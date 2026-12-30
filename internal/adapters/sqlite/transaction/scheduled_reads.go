package transaction

import (
	"context"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	connectorsdata "github.com/dearsprout/sprout/internal/features/connectors/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func FreshScheduledReads(ctx context.Context, db *common.DB, w workdata.Work) (context.Context, error) {
	proofs := map[string]proactivitydata.ConnectorResearchProof{}
	err := checkScheduledReads(ctx, db, w, proofs)
	return context.WithValue(ctx, proactivitydata.ConnectorResearchProofKey{}, proofs), err
}

// Rebuild the expected receipts from the original log, including before
// compaction. ApprovalFor only prepares the current built-in plan. It cannot
// invoke the provider, charge quota, prompt the user or consume an approval.
func checkScheduledReads(ctx context.Context, db *common.DB, w workdata.Work, proofs map[string]proactivitydata.ConnectorResearchProof) error {
	_, items, _, err := common.LoadRun(ctx, db.Pool, w.ID)
	if err != nil {
		return err
	}
	db.ContextMu.RLock()
	plan := db.ScheduledReadPlan
	db.ContextMu.RUnlock()
	run := proactivitydata.ScheduledReads{WorkID: w.ID, SessionID: w.SessionID}
	type key struct {
		step int
		id   string
	}
	calls := make(map[key]tool.Call)
	proof := proactivitydata.ConnectorResearchProof{At: time.Now()}
	valid := true
	for _, it := range items {
		if len(it.Replaces) > 0 {
			continue
		}
		for _, c := range it.Calls() {
			if c.Name == connectorsdata.InvokeConnector {
				calls[key{c.Step, c.ID}] = c
			}
		}
		if it.Role != "tool" || it.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		c, found := calls[key{it.ToolRound, it.CallID()}]
		if !found && (it.Event == nil || it.Event.Tool != connectorsdata.InvokeConnector) {
			continue
		}
		if !found || !it.Quoted || it.TrustedInstruction || plan == nil {
			valid = false
			break
		}
		action, needs, err := plan(ctx, w, c.Step, c)
		if err != nil || !needs || !action.BackgroundConnectorRead || action.ConnectorMode != permissions.Allow {
			valid = false
			break
		}
		text := it.Text()
		run.Add(c.Step, c.ID, connectorsdata.ReadDigest(w.SessionID, w.ID, c, action.Digest, text), text)
	}
	if valid {
		slices.Sort(run.Digests)
		proof.Source = proactivitydata.Digest(run)
	}
	proofs[run.Key()] = proof
	return ctx.Err()
}

const scheduledReadPrefix = "connector:"

// Recheck the durable set under the writer lock. A changed result, missing
// receipt, or stale authorization cannot silently become a local-only draft.
func ScheduledReadSignature(ctx context.Context, db common.RunReader, session, work, local string) (string, bool, error) {
	run := proactivitydata.ScheduledReads{SessionID: session, WorkID: work}
	rows, err := db.QueryContext(ctx, `SELECT step_seq,call_id,result_json->>'EvidenceDigest',result_json->>'Text' FROM run_call_receipts
		WHERE run_id=? AND is_replayable AND result_json->>'Status'='completed' AND result_json->>'EvidenceDigest' IS NOT NULL
		AND result_json->>'Quoted' AND NOT (result_json->>'Trusted') AND NOT (result_json->>'IsError') AND result_json->>'Effect'=''`, work)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		var step int
		var id, digest, text string
		if err := rows.Scan(&step, &id, &digest, &text); err != nil {
			return "", false, err
		}
		run.Add(step, id, digest, text)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	slices.Sort(run.Digests)
	if !proactivitydata.ConnectorResearchProven(ctx, nil, run) {
		return "", false, nil
	}
	if len(run.Digests) == 0 {
		return local, true, nil
	}
	var mode string
	if err := db.QueryRowContext(ctx, "SELECT connectors FROM permission_policy WHERE singleton").Scan(&mode); err != nil {
		return "", false, err
	}
	return scheduledReadPrefix + proactivitydata.Digest([]any{local, run}), mode == permissions.AskSensitive, nil
}

// Resolve only drafts that actually used a connector. A draft enqueued after
// this read is left pending for the next tick, never sent without its proof.
func FreshDueScheduledReads(ctx context.Context, db *common.DB, now time.Time) (context.Context, error) {
	rows, err := db.Pool.QueryContext(ctx, `SELECT c.session_id,coalesce(r.request_id,d.source_run_id)
		FROM deliveries d JOIN research_delivery_contexts c USING(delivery_id)
		LEFT JOIN job_runs r ON r.job_run_id=d.source_run_id AND r.job_id=d.job_id
		WHERE d.status='pending' AND d.next_attempt_at<=? AND c.verification_key LIKE ? ORDER BY d.created_at,d.delivery_id LIMIT 200`, common.TimeBind(now.Truncate(time.Second)), scheduledReadPrefix+"%")
	if err != nil {
		return ctx, err
	}
	works, err := common.CollectRows(rows, func(row common.Scanner) (workdata.Work, error) {
		var w workdata.Work
		w.Kind, w.Scheduled, w.ScheduledFollowup = "research", true, true
		err := row.Scan(&w.SessionID, &w.ID)
		return w, err
	})
	if err != nil {
		return ctx, err
	}
	proofs := map[string]proactivitydata.ConnectorResearchProof{}
	for _, w := range works {
		if err := checkScheduledReads(ctx, db, w, proofs); err != nil {
			return ctx, err
		}
	}
	return context.WithValue(ctx, proactivitydata.ConnectorResearchProofKey{}, proofs), nil
}
