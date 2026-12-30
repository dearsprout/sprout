package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLiteConfigurationUsesOneLocalPath(t *testing.T) {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "SPROUT_") {
			t.Setenv(key, "")
		}
	}
	root := t.TempDir()
	t.Setenv("SPROUT_HOME", filepath.Join(root, "state"))
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DatabasePath != filepath.Join(root, "state", "sprout.db") {
		t.Fatal("wrong default database", cfg.DatabasePath)
	}
	t.Setenv("SPROUT_DATABASE_PATH", filepath.Join(root, "custom", "sprout.db"))
	cfg, err = LoadConfig()
	if err != nil || cfg.DatabasePath != filepath.Join(root, "custom", "sprout.db") {
		t.Fatal("explicit database", cfg.DatabasePath, err)
	}
	t.Setenv("SPROUT_DATABASE_PATH", "relative.db")
	if _, err = LoadConfig(); err == nil {
		t.Fatal("relative database accepted")
	}
	t.Setenv("SPROUT_DATABASE_PATH", "https://example.invalid/db")
	if _, err = LoadConfig(); err == nil {
		t.Fatal("database URL accepted")
	}
}
