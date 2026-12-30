package integration_test

import (
	"encoding/json"
	"errors"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDelegationCoordinatorParksAndRoutesPrivateChildren(t *testing.T) {
	for _, mode := range []string{"settle after park", "settle before park", "cancel while parked", "fail while executing"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			source, fork := delegationFork(t, s, ctx)
			root := submitDelegationFixture(t, s, ctx, workdata.Submission{
				SessionID: fork.ID, Model: "primary-fixture", Text: "Report the coordinated result.",
			})
			root = sqltest.ClaimDelegationFixture(t, s, ctx, root.ID)
			delegate := func(parent workdata.Work, text string) workdata.Work {
				t.Helper()
				work, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{
					ID: recorderr.NewID(), SessionID: parent.SessionID, ParentID: parent.ID,
					Kind: "subagent", Model: "delegate-fixture", DelegationTitle: "核对报告", Text: text,
				})
				sqltest.Require(t, err)
				return work
			}
			coordinator := delegate(root, "PRIVATE-COORDINATOR-REQUEST")
			sqltest.Require(t, s.Finish(ctx, root, "I will tell you when the work finishes.", ""))
			coordinator = sqltest.ClaimDelegationFixture(t, s, ctx, coordinator.ID)
			if !coordinator.CanCoordinate() {
				t.Fatalf("direct delegate did not keep depth one: %+v", coordinator)
			}
			first := delegate(coordinator, "PRIVATE-LEAF-REQUEST")
			second := delegate(coordinator, "PRIVATE-CANCELLED-LEAF-REQUEST")
			if first.DelegationDepth != 2 || first.DelegationRecipientID != coordinator.ID || first.CanCoordinate() {
				t.Fatalf("incorrect leaf scope: %+v", first)
			}
			active, err := s.DelegatedChildren(ctx, coordinator)
			sqltest.Require(t, err)
			if len(active) != 2 || active[0].ID != first.ID || active[0].State != "queued" {
				t.Fatalf("coordinator cannot read its active children: %+v", active)
			}
			visible, err := s.DelegationTasks(ctx, delegationdata.TaskQuery{SessionID: fork.ID, FinishedLimit: 10})
			sqltest.Require(t, err)
			if len(visible) != 1 || visible[0].ID != coordinator.ID {
				t.Fatalf("root could read a nested leaf: %+v", visible)
			}
			if err := s.Finish(ctx, coordinator, "premature result", ""); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatalf("busy coordinator settled before its children: %v", err)
			}
			if err := sqltest.CancelDelegation(s, ctx, coordinator, root.ID); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatalf("coordinator could cancel its own root: %v", err)
			}

			park := func() {
				t.Helper()
				checkpoint, err := json.Marshal(sqltest.RunFixture{Version: 1,
					System:   "coordinator fixture",
					Messages: []runagent.Item{runagent.Text("user", coordinator.Text)},
					Join:     true,
				})
				sqltest.Require(t, err)
				parked, err := sqltest.ParkDelegation(s, ctx, coordinator, checkpoint)
				sqltest.Require(t, err)
				if !parked {
					t.Fatal("coordinator did not give up its worker")
				}
				if err := s.Finish(ctx, coordinator, "stale coordinator result", ""); !errors.Is(err, job.ErrLease) {
					t.Fatalf("coordinator kept its old lease: %v", err)
				}
				if err := sqltest.CancelDelegation(s, ctx, coordinator, second.ID); !errors.Is(err, job.ErrLease) {
					t.Fatalf("coordinator kept its old cancel permission: %v", err)
				}
			}
			if mode == "settle after park" || mode == "cancel while parked" {
				park()
				status, err := s.AssistantStatus(ctx, fork.ID)
				sqltest.Require(t, err)
				if status.RecoveringCount != 0 || status.RunningCount != 0 || status.QueuedCount != 2 {
					t.Fatalf("parked coordinator counted as a worker: %+v", status)
				}
			}
			first = sqltest.ClaimDelegationFixture(t, s, ctx, first.ID)
			if _, err := sqltest.SubmitDelegation(s, ctx, first, workdata.Submission{
				ID: recorderr.NewID(), SessionID: fork.ID, ParentID: first.ID, Kind: "subagent",
				Model: "delegate-fixture", Text: "Invalid deeper child.",
			}); !errors.Is(err, recorderr.ErrInvalid) {
				t.Fatalf("leaf could spawn: %v", err)
			}
			sqltest.AssertDelegationCount(t, s, ctx, root.ID, 0)
			switch mode {
			case "cancel while parked", "fail while executing":
				want := "cancelled"
				if mode == "cancel while parked" {
					sqltest.Require(t, s.CancelWork(ctx, coordinator.ID))
				} else {
					want = "failed"
					sqltest.Require(t, s.Finish(ctx, coordinator, "", "PRIVATE-COORDINATOR-FAILURE"))
				}
				for _, id := range []string{first.ID, second.ID} {
					child, err := s.WorkByID(ctx, fork.ID, id)
					sqltest.Require(t, err)
					if child.State != "cancelled" {
						t.Fatalf("coordinator terminalization left child %s in %q", id, child.State)
					}
				}
				if err := s.Finish(ctx, first, "late private result", ""); !errors.Is(err, job.ErrLease) {
					t.Fatalf("cancelled leaf could settle: %v", err)
				}
				next := sqltest.AssertDelegationCount(t, s, ctx, root.ID, 1)
				results, err := s.DelegatedResults(ctx, next)
				sqltest.Require(t, err)
				if len(results) != 1 || results[0].ID != coordinator.ID || results[0].State != want {
					t.Fatalf("root got the wrong result: %+v", results)
				}
			default:
				sqltest.Require(t, s.Finish(ctx, first, "PRIVATE-LEAF-REPORT", ""))
				sqltest.AssertDelegationCount(t, s, ctx, root.ID, 0)
				if mode == "settle before park" {
					sqltest.Require(t, sqltest.CancelDelegation(s, ctx, coordinator, second.ID))
					park()
				} else {
					sqltest.Require(t, s.CancelWork(ctx, second.ID))
				}
				sqltest.AssertDelegationCount(t, s, ctx, root.ID, 0)
				resumed := sqltest.ClaimDelegationFixture(t, s, ctx, coordinator.ID)
				if resumed.Generation != coordinator.Generation+1 || !resumed.CanCoordinate() {
					t.Fatalf("coordinator lost its identity: %+v", resumed)
				}
				children, err := s.DelegatedChildren(ctx, resumed)
				sqltest.Require(t, err)
				if len(children) != 2 || children[0].ID != first.ID || children[0].Result != "PRIVATE-LEAF-REPORT" ||
					children[1].ID != second.ID || children[1].State != "cancelled" {
					t.Fatalf("coordinator did not recover both results: %+v", children)
				}
				sqltest.Require(t, s.Finish(ctx, resumed, "PRIVATE-COORDINATOR-REPORT", ""))
				next := sqltest.AssertDelegationCount(t, s, ctx, root.ID, 1)
				results, err := s.DelegatedResults(ctx, next)
				sqltest.Require(t, err)
				if len(results) != 1 || results[0].ID != coordinator.ID || results[0].Result != "PRIVATE-COORDINATOR-REPORT" {
					t.Fatalf("root saw more than its direct coordinator: %+v", results)
				}
			}
			next := sqltest.AssertDelegationCount(t, s, ctx, root.ID, 1)
			if _, err := s.WorkByID(ctx, source.ID, next.ID); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatalf("continuation crossed session boundary: %v", err)
			}
			next = sqltest.ClaimDelegationFixture(t, s, ctx, next.ID)
			const answer = "The coordinator finished."
			sqltest.Require(t, s.Finish(ctx, next, answer, ""))
			assertDelegationPublicPrivacy(t, s, ctx, fork.ID, answer, "PRIVATE-COORDINATOR-REQUEST",
				"PRIVATE-LEAF-REQUEST", "PRIVATE-CANCELLED-LEAF-REQUEST", "PRIVATE-LEAF-REPORT",
				"PRIVATE-COORDINATOR-REPORT", "PRIVATE-COORDINATOR-FAILURE", "late private result")
		})
	}
}
