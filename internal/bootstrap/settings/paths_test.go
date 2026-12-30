package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfiguredDirectoriesDoNotDependOnWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SPROUT_HOME", filepath.Join(root, "state"))
	t.Setenv("SPROUT_CACHE_DIR", filepath.Join(root, "cache"))
	t.Setenv("SPROUT_WORKSPACE_DIR", filepath.Join(root, "workspace"))
	t.Setenv("SPROUT_LISTEN", "127.0.0.1:0")
	before, err := Load("", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	after, err := Load("", "", nil)
	if err != nil || after.Home != before.Home || after.CacheRoot != before.CacheRoot || after.WorkspaceDir != before.WorkspaceDir {
		t.Fatalf("configured roots changed: %v", err)
	}
}

func TestInitialConfigIsPrivateEditableAndNeverReplaced(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := InitializeConfig(path); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode() != 0600 {
		t.Fatal(err)
	}
	cfg, err := Load(dir, path, nil)
	if err != nil || cfg.ConfigRevision == 0 {
		t.Fatal(err)
	}
	const existing = "# comment\nsettings: {}\n"
	if err := os.WriteFile(path, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	if err := InitializeConfig(path); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != existing {
		t.Fatal("existing config changed")
	}
}
