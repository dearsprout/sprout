package external

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// The in-process reservation spans open through Close, including publication.
// A parked owner is protected separately by the durable work state.
func (x *run) reserveThread(ctx context.Context) (func(), error) {
	release := func() {}
	x.store, _ = x.log.(agent.ThreadLog)
	p := x.state.Plan
	if x.store == nil || p == nil || p.Key == "" || x.in.Volatile {
		x.state.Plan = nil
		return release, nil
	}
	unlock, ok := x.store.TryThread(x.Name, p.Key)
	if !ok {
		if x.state.ThreadID != "" {
			return release, &agent.PersistenceError{Cause: Interrupted}
		}
		x.state.Plan = nil
		return release, nil
	}
	r, err := x.store.LookupThread(ctx, x.Name, p.Key)
	if err != nil {
		return unlock, &agent.PersistenceError{Cause: err}
	}
	if x.state.ThreadID != "" {
		if r.Owner != x.in.RunID || r.ID != x.state.ThreadID {
			// A retired handle cannot be resumed with its stale prefix.
			if r.ID != "" || x.in.Thread == nil || x.in.Thread.Key != p.Key {
				return unlock, agent.ErrContract
			}
			x.resetThread()
			return unlock, nil
		}
		// A crash between sending the initial input and committing its
		// acknowledgement leaves an ambiguous rollout. Rebuild from the log,
		// never replay that input onto the same handle.
		if x.state.Full && x.cp.Inference.Active {
			x.resetThread()
		}
		return unlock, nil
	}
	if r.Busy && r.Owner != x.in.RunID {
		x.state.Plan = nil
	} else if r.ID != "" && !r.Failed && r.Model == x.cp.Model && r.Position.RunID == r.Owner {
		x.candidate = &r
	}
	return unlock, nil
}

// A changed excerpt cannot be spliced into an existing transcript. If any
// unknown entry falls outside the unabridged suffix, rebuild with the usual
// bounded projection. Never compare bodies: distinct input may be identical.
func (x *run) selectThread(r agent.ThreadRecord) {
	p := x.state.Plan
	start := len(p.History) - p.Recent
	prefix := x.state.HistoryCount - p.Recent
	if start < 0 || prefix < 0 || p.Recent < 0 || r.Owner == "" {
		return
	}
	var skip []int64
	for i := 0; i < prefix; i++ {
		skip = append(skip, int64(i+1))
	}
	matched := false
	for i, v := range p.History {
		known := v.RunID == r.Owner || slices.Contains(r.Position.Seen, v.Seq)
		if !known && i < start {
			return
		}
		if known {
			matched = true
			if i >= start {
				skip = append(skip, int64(prefix+i-start+1))
			}
		}
	}
	if !matched {
		return
	}
	if p.EvidenceRun == r.Owner {
		skip = append(skip, int64(x.state.HistoryCount+1))
	}
	x.state.Skip = skip
	x.state.ThreadID = r.ID
	x.state.Total = r.Position.Usage
	x.state.Instructions = r.Position.Instructions
	x.state.Fragments = r.Position.Fragments
}

func (x *run) resetThread() {
	x.state.ThreadID = ""
	x.state.Total = llm.Usage{}
	x.state.Fragments = nil
	x.state.Full = true
	x.state.Skip = nil
	x.state.Request = nil
	x.prior = nil
}

func (x *run) instructionID(system string) string {
	if x.state.Plan == nil {
		return ""
	}
	if driver, ok := x.Driver.(interface{ ReplacesInstructions() bool }); ok && driver.ReplacesInstructions() {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(system)))
}

func (x *run) trackThread(create, ack bool) {
	if x.store == nil || x.in.Volatile {
		return
	}
	u := &agent.ThreadUpdate{ID: x.state.ThreadID, Create: create}
	if p := x.state.Plan; p != nil {
		u.Key = p.Key
		if ack {
			pos := &agent.ThreadPosition{RunID: x.in.RunID, Usage: x.state.Total, Instructions: x.state.Instructions, Fragments: x.state.Fragments, Thinking: x.state.Thinking}
			for _, v := range p.History {
				pos.Seen = append(pos.Seen, v.Seq)
			}
			u.Position = pos
		}
	}
	if create || u.Key != "" {
		x.update = u
	}
}
