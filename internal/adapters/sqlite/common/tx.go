package common

import (
	"context"
	"database/sql"
	"slices"
	"sync"
)

// Tx owns the metadata and policy snapshot for one database transaction.
// Readers and writers share the same transaction-local cache. No global map
// or cleanup hook is needed when a transaction is committed or abandoned.
type Tx struct {
	*sql.Tx
	Files        ArtifactFiles
	removed      []removedFile
	LiveProgress *sync.Map
	Rules        *Policies
	metadata     backgroundTransaction
	appChanges   map[string]bool
	watcherStops [][2]string
}

// StopWatchers cancels the matching runs only after commit. Empty filters match all.
func (tx *Tx) StopWatchers(session, id string) {
	tx.watcherStops = append(tx.watcherStops, [2]string{session, id})
}

// AppChanged records an invalidation, never an effect from an uncommitted transaction.
func (tx *Tx) AppChanged(id string, stateChange bool) {
	if tx.appChanges == nil {
		tx.appChanges = make(map[string]bool)
	}
	tx.appChanges[id] = stateChange
}

func (s *DB) BeginTx(ctx context.Context, options *sql.TxOptions) (*Tx, error) {
	raw, err := s.Pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return s.bind(raw), nil
}

func (s *DB) bind(tx *sql.Tx) *Tx {
	s.ContextMu.RLock()
	admission := s.Admission
	source := s.contextSource
	definitions := s.researchDefinitions
	plans := slices.Clone(s.ResearchPlans)
	validator := s.CapabilityValidator
	s.ContextMu.RUnlock()
	return &Tx{Tx: tx, Files: s.Files, LiveProgress: &s.LiveProgress, Rules: s.Rules, metadata: backgroundTransaction{Admission: admission, source: source, definitions: definitions, researchPlans: plans, CapabilityValidator: validator}}
}
