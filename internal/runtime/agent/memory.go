package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/dearsprout/sprout/internal/runtime/job"
)

// MemoryLog scopes non-resumable, unleased requests to one invocation.
type MemoryLog struct {
	mu      sync.Mutex
	records map[string]memoryRecord
}
type memoryRecord struct {
	cp    []byte
	items []Item
}

func (m *MemoryLog) Commit(ctx context.Context, l job.Lease, id string, b []Item, cp Checkpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.records == nil {
		m.records = map[string]memoryRecord{}
	}
	r := m.records[id]
	if int64(len(r.items)+len(b)) != cp.ItemSeq {
		return errors.New("stale cursor")
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	m.records[id] = memoryRecord{raw, append(r.items, b...)}
	return nil
}
func (m *MemoryLog) Load(ctx context.Context, id string) (Checkpoint, []Item, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[id]
	var cp Checkpoint
	var err error
	if ok {
		err = json.Unmarshal(r.cp, &cp)
	}
	return cp, append([]Item{}, r.items...), ok, err
}
func (m *MemoryLog) RunRuntime(_ context.Context, id string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[id]
	if !ok {
		return "", false, nil
	}
	var v struct{ Runtime string }
	err := json.Unmarshal(r.cp, &v)
	return v.Runtime, true, err
}

func (m *MemoryLog) Since(ctx context.Context, id string, n int64) ([]Item, error) {
	_, items, _, err := m.Load(ctx, id)
	if n >= int64(len(items)) {
		return nil, err
	}
	return items[n:], err
}

type memoryScope struct{}

// WithMemoryLog gives related unleased runs a single invocation-scoped journal.
func WithMemoryLog(ctx context.Context, m *MemoryLog) context.Context {
	return context.WithValue(ctx, memoryScope{}, m)
}

// MemoryLogFrom returns the journal shared by related unleased runs, if any.
func MemoryLogFrom(ctx context.Context) *MemoryLog {
	log, _ := ctx.Value(memoryScope{}).(*MemoryLog)
	return log
}
