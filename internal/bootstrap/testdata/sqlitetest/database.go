// Package sqlitetest assembles isolated stores and real runtime fixtures for
// external SQLite tests. Production packages must not import testdata.
package sqlitetest

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/artifactfiles"
	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	outbound "github.com/dearsprout/sprout/internal/adapters/network"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Database always owns a fresh local test database. It never consults a server
// or a production environment variable; restart probes reuse only this path.
func Database(t *testing.T) (*sqlite.Store, context.Context) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.sqlite")
	t.Setenv("SPROUT_TEST_DATABASE_PATH", path)
	ctx := t.Context()
	s, err := sqlite.Open(ctx, path, policies.New())
	Require(t, err)
	s.Files = artifactfiles.New(filepath.Dir(path))
	t.Cleanup(s.Close)
	Require(t, s.Migrate(ctx))
	Require(t, s.Migrate(ctx))
	return s, ctx
}

func Workspace(t *testing.T) *fileexec.Service {
	t.Helper()
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), nil)
	Require(t, err)
	t.Cleanup(func() { Require(t, files.Close()) })
	return files
}

func Require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// PinPrompts mirrors admission before a fixture writes a current checkpoint.
func PinPrompts(t *testing.T, s *sqlite.Store, work workdata.Work) {
	t.Helper()
	raw, err := json.Marshal(prompt.Defaults())
	Require(t, err)
	_, err = s.PinWorkPrompts(t.Context(), work, raw)
	Require(t, err)
}

// SnapshotRows compares every returned field, including binary values.
func SnapshotRows(t *testing.T, s *sqlite.Store, ctx context.Context, query string, args ...any) []byte {
	t.Helper()
	rows, err := s.Pool.QueryContext(ctx, query, args...)
	Require(t, err)
	defer rows.Close()
	columns, err := rows.Columns()
	Require(t, err)
	encoded := []string{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(values))
		for i := range values {
			pointers[i] = &values[i]
		}
		Require(t, rows.Scan(pointers...))
		item := map[string]any{}
		for i, name := range columns {
			item[name] = values[i]
		}
		raw, err := json.Marshal(item)
		Require(t, err)
		encoded = append(encoded, string(raw))
	}
	Require(t, rows.Err())
	sort.Strings(encoded)
	raw := []json.RawMessage{}
	for _, row := range encoded {
		raw = append(raw, json.RawMessage(row))
	}
	result, err := json.Marshal(raw)
	Require(t, err)
	return result
}

func Route(t *testing.T) *outbound.Route {
	t.Helper()
	r, err := outbound.New(outbound.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
