package common

import (
	"context"
	"encoding/json"
	"sync"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TransactionMetadata(tx *Tx) *backgroundTransaction {
	if tx == nil {
		return nil
	}
	return &tx.metadata
}

func TransactionContext(tx *Tx) *proactivitydata.UserContext {
	t := TransactionMetadata(tx)
	if t == nil || t.source == nil {
		return nil
	}
	t.once.Do(func() {
		t.snapshot, t.MemoryDigest = tx.Rules.Proactivity.ContextSnapshot(t.source())
	})
	return t.snapshot
}

// Bind private context to this instance; callers never supply filesystem paths.
func (s *DB) SetBackgroundContextSource(source func() (proactivitydata.UserContext, error)) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.contextSource = source
}

type backgroundTransaction struct {
	Admission           func() json.RawMessage
	MemoryDigest        string
	SourceQueries       int
	LocalReadSnapshot   bool
	LocalSources        map[string]*proactivitydata.LocalSource
	source              func() (proactivitydata.UserContext, error)
	once                sync.Once
	snapshot            *proactivitydata.UserContext
	definitions         func(bool) []connectorcontract.ResearchDefinition
	definitionsOnce     sync.Once
	definitionsSnapshot []connectorcontract.ResearchDefinition
	definitionsErr      error
	researchPlans       []string
	CapabilityValidator func(context.Context, []skills.ResearchUse, map[string]skills.Policy) error
}

// Only an explicitly metadata-only source belongs here. No account probes.
func (s *DB) SetResearchDefinitions(source func(hasPhone bool) []connectorcontract.ResearchDefinition) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.researchDefinitions = source
}

func TransactionDefinitions(ctx context.Context, tx *Tx) ([]connectorcontract.ResearchDefinition, error) {
	if t := TransactionMetadata(tx); t != nil {
		t.definitionsOnce.Do(func() {
			if t.definitions != nil {
				registered, err := tx.HasIOSInstallation(ctx)
				if err != nil {
					t.definitionsErr = err
					return
				}
				t.definitionsSnapshot = t.definitions(registered)
			}
		})
		return t.definitionsSnapshot, t.definitionsErr
	}
	return nil, nil
}

func TransactionResearchPlans(tx *Tx) []string {
	if t := TransactionMetadata(tx); t != nil {
		return t.researchPlans
	}
	return nil
}
