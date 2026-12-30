package process_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestProcessResourceReplyPersistsCounters(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "resource receipt"})
	sqltest.Require(t, err)
	w, owner, call := admittedProcessFixture(t, s, session.ID)
	c := completionFor(owner)
	cpu, memory, zero := int64(42), int64(64<<20), int64(0)
	c.Result.Resources = &execcontract.ResourceUsage{CPUUsageUsec: &cpu, OOMKills: &zero, SharedMemoryLimitBytes: &memory}
	sqltest.Require(t, s.CommitProcessReply(ctx, c))
	wire, found, err := s.ProcessToolReply(ctx, w, call)
	sqltest.Require(t, err)
	if !found {
		t.Fatal("missing tool receipt")
	}
	// Mutating a producer-owned pointer cannot change the committed snapshot.
	cpu = 99
	if !errors.Is(s.CommitProcessReply(ctx, c), recorderr.ErrConflict) {
		t.Fatal("changed counters bypassed immutable completion")
	}
	sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
	s.Close()
	s2, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer s2.Close()
	w, err = s2.Claim(ctx, "resource-recovery", time.Minute)
	sqltest.Require(t, err)
	got, found, err := s2.ProcessToolReply(ctx, w, call)
	sqltest.Require(t, err)
	if !found || got != wire {
		t.Fatal("resource wire changed across database reopen")
	}
	var result execcontract.Result
	sqltest.Require(t, json.Unmarshal([]byte(got), &result))
	u := result.Resources
	if u == nil || u.CPUUsageUsec == nil || *u.CPUUsageUsec != 42 || u.OOMKills == nil || *u.OOMKills != 0 || u.MemoryPeakBytes != nil || u.CPUThrottledUsec != nil {
		t.Fatalf("unknown and measured counters changed: %+v", u)
	}
	rs, err := s2.ProcessResults(ctx, w, 0)
	sqltest.Require(t, err)
	if len(rs) != 0 {
		t.Fatal("inline resource receipt redelivered")
	}
}
