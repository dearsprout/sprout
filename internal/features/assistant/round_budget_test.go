package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

func TestBrowserBudgetIsSixteenAndKeepsReportAllowance(t *testing.T) {
	w := workdata.Work{Submission: workdata.Submission{Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}
	r := newTestRuntime(&workStore{}, inference.Config{}, nil, nil, nil, nil)
	for _, rounds := range []int{8, 15, 16} {
		cp := runFixture{Version: 1, Rounds: rounds, System: "browser fixture", Messages: []runagent.Item{runagent.Text("user", "browse")}}
		if got := remainingWorkModelRounds(w, cp); got != 16-rounds {
			t.Fatalf("rounds=%d remaining=%d", rounds, got)
		}
		role, err := r.declare(t.Context(), w)
		if err != nil {
			t.Fatal(err)
		}
		cp.Finalizing = rounds >= role.Agent.Budget.MaxSteps
		if role.Agent.Output.Final.Attempts != 2 {
			t.Fatal("missing report allowance")
		}
		if cp.Finalizing != (rounds == 16) || cp.FinalAttempts != 0 {
			t.Fatalf("rounds=%d completion=%+v", rounds, cp)
		}
	}
	w.DelegationRole = ""
	if got := remainingWorkModelRounds(w, runFixture{Rounds: 8}); got != 0 {
		t.Fatalf("ordinary task budget changed: %d", got)
	}
}
