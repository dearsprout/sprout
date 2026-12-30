package agent

import (
	"context"
	"maps"
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

// Fragment identifies a dynamic renderer across changes to the set of
// installed renderers. EachTurn marks instructions that expire after one turn.
type Fragment struct {
	ID       string
	EachTurn bool
}

// AddDynamic preserves the order and rendering contract for all engines.
// A role may be derived from a shared definition.
func (a *Agent) AddDynamic(f Fragment, render prompt.Dynamic) {
	a.Fragments = maps.Clone(a.Fragments)
	if a.Fragments == nil {
		a.Fragments = make(map[int]Fragment)
	}
	a.Fragments[len(a.Dynamic)] = f
	a.Dynamic = append(slices.Clip(a.Dynamic), render)
}

// ThreadInput describes the source window BEFORE it is shortened. The last
// Recent entries correspond one for one to the tail of RunInput.History.
type ThreadInput struct {
	Key         string
	History     []ThreadEntry
	Recent      int
	EvidenceRun string
}

type ThreadEntry struct {
	Seq   int64
	RunID string
}

// ThreadPosition contains identifiers only. Order of publication need not
// match order of admission, so a high-water mark alone is insufficient.
type ThreadPosition struct {
	RunID        string
	Seen         []int64
	Usage        llm.Usage
	Instructions string
	Fragments    map[string]string `json:",omitempty"`
	Thinking     llm.ThinkingMode
}

type ThreadRecord struct {
	ID, Model, Owner string
	Busy, Failed     bool
	Position         ThreadPosition
}

// ThreadUpdate accompanies a single RunLog.Commit. A nil Position opens
// the handle without acknowledging any new input.
type ThreadUpdate struct {
	ID, Key  string
	Create   bool
	Position *ThreadPosition
}

type ThreadLog interface {
	TryThread(runtime, key string) (release func(), ok bool)
	LookupThread(ctx context.Context, runtime, key string) (ThreadRecord, error)
}
