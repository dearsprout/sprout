package bootstrap

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/exec/resources"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/registry"
)

func TestRemovedSkillPolicyDoesNotPublishMissingPackage(t *testing.T) {
	s, ctx := sqltest.Database(t)
	dir := t.TempDir()
	const id = "retired-sample"
	folder := filepath.Join(dir, id)
	sqltest.Require(t, os.Mkdir(folder, 0700))
	sqltest.Require(t, os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: retired-sample\ndescription: sample\n---\nSample"), 0600))
	_, err := s.SaveSkillPolicy(ctx, id, skill.Policy{Enabled: true}, 0)
	sqltest.Require(t, err)
	var items []skill.Skill
	catalog := skill.NewLiveCatalog(func() []skill.Skill { return items }, s)
	check := func(want int) {
		t.Helper()
		items, err = registry.ManagedSkills(resources.Reader{}, "", dir)
		sqltest.Require(t, err)
		list, err := catalog.List(ctx)
		sqltest.Require(t, err)
		visible, err := catalog.ForModel(ctx, nil)
		sqltest.Require(t, err)
		if len(list) != want || len(visible) != want {
			t.Fatalf("list=%v visible=%v", list, visible)
		}
	}
	check(1)
	sqltest.Require(t, os.RemoveAll(folder))
	check(0)
}
