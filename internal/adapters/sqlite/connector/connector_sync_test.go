package connector_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	runtimejob "github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestConnectorSyncPagesAndLeaseRecovery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	job := connectorcontract.SyncJob{
		ConnectorID: "sync-fixture", AccountID: recorderr.NewID(), FetchKind: "sync-calendar",
		Generation: 1, Cadence: 60 * time.Minute,
	}
	digest := sha256.Sum256([]byte(job.AccountID))
	job.Plan = hex.EncodeToString(digest[:])
	sqltest.Require(t, s.ConfigureConnectorSync(ctx, []connectorcontract.SyncJob{job}))
	claimed, err := s.ClaimConnectorSync(ctx, nil)
	sqltest.Require(t, err)
	if claimed.Token != "" {
		t.Fatal("an unconfigured process claimed an existing sync")
	}
	claimed, err = s.ClaimConnectorSync(ctx, []string{job.Plan})
	sqltest.Require(t, err)
	if claimed.Token == "" || claimed.Plan != job.Plan || claimed.ScheduledFor.IsZero() || len(claimed.Cursors) != 0 {
		t.Fatalf("unexpected first claim: %+v", claimed)
	}
	other, err := s.ClaimConnectorSync(ctx, []string{job.Plan})
	sqltest.Require(t, err)
	if other.Token != "" {
		t.Fatal("another worker obtained a live lease")
	}
	page := connectorcontract.SyncPage{Cursor: "page-2", More: true, Observations: []connectorcontract.SyncObservation{
		{ID: "observation1", Evidence: json.RawMessage(`{"visible":true}`)},
	}}
	sqltest.Require(t, s.CommitConnectorSyncPage(ctx, claimed, "events.list", "", page))
	page.Cursor = "invalid-page"
	page.Observations[0].Evidence = json.RawMessage(`"not an object"`)
	if err := s.CommitConnectorSyncPage(ctx, claimed, "events.list", "page-2", page); err == nil {
		t.Fatal("invalid observation did not roll back the page")
	}
	page.Cursor = "settled"
	page.Observations[0].Evidence = json.RawMessage(`{"visible":false}`)
	sqltest.Require(t, s.CommitConnectorSyncPage(ctx, claimed, "events.list", "page-2", page))
	if err := s.CommitConnectorSyncPage(ctx, claimed, "events.list", "page-2", page); !errors.Is(err, runtimejob.ErrLease) {
		t.Fatalf("old page was not fenced: %v", err)
	}
	sqltest.Require(t, s.FinishConnectorSync(ctx, claimed, "complete"))
	var retained bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (evidence_json->>'visible') FROM connector_sync_observations
		WHERE connector_id=?1 AND account_id=?2 AND observation_id='observation1'`, job.ConnectorID, job.AccountID).Scan(&retained))
	if !retained {
		t.Fatal("duplicate observation overwrote the retained page")
	}
	other, err = s.ClaimConnectorSync(ctx, []string{job.Plan})
	sqltest.Require(t, err)
	if other.Token != "" {
		t.Fatal("completed round ran again before its cadence")
	}

	// An exact configuration reload retains prior progress. An uncertain
	// invocation recovered after its lease deadline blocks that generation.
	sqltest.Require(t, s.ConfigureConnectorSync(ctx, []connectorcontract.SyncJob{job}))
	_, err = s.Pool.ExecContext(ctx, `UPDATE connector_sync_accounts SET next_due_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00')
		WHERE plan_sha256=?1`, job.Plan)
	sqltest.Require(t, err)
	restarted, err := s.ClaimConnectorSync(ctx, []string{job.Plan})
	sqltest.Require(t, err)
	if restarted.Token == "" || restarted.Cursors["events.list"] != "settled" {
		t.Fatalf("restart lost its page checkpoint: %+v", restarted)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE connector_sync_accounts SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00'),
		next_due_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE plan_sha256=?1`, job.Plan)
	sqltest.Require(t, err)
	other, err = s.ClaimConnectorSync(ctx, []string{job.Plan})
	sqltest.Require(t, err)
	if other.Token != "" {
		t.Fatal("expired unknown round was retried")
	}
	if err := s.FinishConnectorSync(ctx, restarted, "complete"); !errors.Is(err, runtimejob.ErrLease) {
		t.Fatalf("late finish was not fenced: %v", err)
	}
	var outcome string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT last_outcome FROM connector_sync_accounts WHERE plan_sha256=?1`, job.Plan).Scan(&outcome))
	if outcome != "outcome_unknown" {
		t.Fatalf("expired round outcome = %s", outcome)
	}
	job.Generation++
	digest = sha256.Sum256([]byte(job.AccountID + "new-generation"))
	job.Plan = hex.EncodeToString(digest[:])
	sqltest.Require(t, s.ConfigureConnectorSync(ctx, []connectorcontract.SyncJob{job}))
	newGeneration, err := s.ClaimConnectorSync(ctx, []string{job.Plan})
	sqltest.Require(t, err)
	if newGeneration.Token == "" || len(newGeneration.Cursors) != 0 {
		t.Fatalf("new account generation inherited an old cursor: %+v", newGeneration)
	}
	sqltest.Require(t, s.FinishConnectorSync(ctx, newGeneration, "permission_denied"))
}
