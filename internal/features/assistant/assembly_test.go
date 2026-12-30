package assistant

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	connectorstools "github.com/dearsprout/sprout/internal/features/connectors/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
)

func newTestRuntime(store interface {
	Store
	toolspkg.Store
}, config inference.Config, catalogue *skills.Catalog, documents *identity.Documents, manager browserdata.Browser, connectors connectorstools.Connectors, opts ...toolspkg.Option) *Runtime {
	model := inference.New(config)
	search := fixtureSearch(config)
	r := fixtureRuntime(store, model, catalogue, documents, toolspkg.New(store, catalogue, search, documents, manager, connectors, opts...), testAuthorizer(store))
	r.SetSearcher(search)
	return r
}

func testBundledSkillsDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve test source")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "extensions", "skills")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("module root not found")
		}
		dir = parent
	}
}

type testRuntimeStore interface {
	Store
	toolspkg.Store
}
