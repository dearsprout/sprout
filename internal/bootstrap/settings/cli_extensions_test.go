package settings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dearsprout/sprout/internal/config"
)

func TestCLIAssistantHomeIsolation(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{InstanceID: "0123456789abcdef0123456789abcdef", Home: filepath.Join(root, "instance")}
	for _, name := range []string{"extensions", "private"} {
		protected := filepath.Join(cfg.Home, name)
		if err := os.MkdirAll(protected, 0700); err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(root, name)
		if err := os.Symlink(protected, alias); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{protected, alias} {
			cfg.WorkspaceDir = filepath.Join(dir, "nested")
			if EnsureAssistantHome(cfg) == nil {
				t.Fatal("assistant allowed inside", dir)
			}
			if _, err := os.Stat(cfg.AssistantHome()); !os.IsNotExist(err) {
				t.Fatal("created files in protected directory", dir, err)
			}
		}
	}
	cfg.WorkspaceDir = filepath.Join(cfg.Home, "workspace")
	if err := EnsureAssistantHome(cfg); err != nil {
		t.Fatal(err)
	}
}
