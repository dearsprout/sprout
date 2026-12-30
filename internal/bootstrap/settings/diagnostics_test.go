package settings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	documentread "github.com/dearsprout/sprout/internal/adapters/document/read"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
)

func TestDoctorReportsOptionalDocumentReader(t *testing.T) {
	if !errors.Is(documentread.Available(), documentcontract.ErrNotIncluded) {
		t.Skip("requires a build without an embedded reader")
	}
	_, ctx := sqltest.Database(t)
	home := t.TempDir()
	sqltest.Require(t, os.Chmod(home, 0700))
	path := filepath.Join(home, "config.yaml")
	sqltest.Require(t, os.WriteFile(path, []byte(providersFixture), 0600))
	cfg, err := Load(home, path, map[string]string{"SPROUT_WORKSPACE_DIR": t.TempDir()})
	sqltest.Require(t, err)
	cfg.DatabasePath = os.Getenv("SPROUT_TEST_DATABASE_PATH")
	checks, err := Diagnose(ctx, cfg, false)
	sqltest.Require(t, err)
	for _, c := range checks {
		if c.Name == "documentReader" && !c.OK && strings.Contains(c.Detail, "PDF") {
			return
		}
	}
	t.Fatal("missing document reader status")
}
