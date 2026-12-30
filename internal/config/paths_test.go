package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstancePaths(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "data")
	t.Setenv("SPROUT_WORKSPACE_DIR", filepath.Join(root, "workspace"))
	t.Setenv("SPROUT_CACHE_DIR", filepath.Join(root, "cache"))
	cfg, err := LoadConfigWithHome(home)
	if err != nil || cfg.AssistantHome() != "" || cfg.CacheDir() != "" {
		t.Fatal("uninitialized", err)
	}
	if _, err = os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("reading created data")
	}
	if err = os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	results := make(chan Config, 8)
	for range cap(results) {
		go func(c Config) {
			if err := c.InitializeInstance(); err != nil {
				t.Error(err)
			}
			results <- c
		}(cfg)
	}
	id := (<-results).InstanceID
	for i := 1; i < cap(results); i++ {
		if (<-results).InstanceID != id {
			t.Fatal("concurrent ID conflict")
		}
	}
	if len(id) != 32 {
		t.Fatal("missing ID")
	}
	if st, e := os.Stat(filepath.Join(home, "instance-id")); e != nil || st.Mode() != 0600 {
		t.Fatal(e)
	}
	if err = os.WriteFile(cfg.DatabasePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(root, "moved")
	if err = os.Rename(home, moved); err != nil {
		t.Fatal(err)
	}
	after, err := LoadConfigWithHome(moved)
	if err != nil || after.AssistantHome() != filepath.Join(cfg.WorkspaceDir, id) || after.CacheDir() != filepath.Join(cfg.CacheRoot, id) {
		t.Fatal("identity changed", err)
	}
	p := filepath.Join(moved, "instance-id")
	for _, bad := range []string{"", "123", strings.Repeat("A", 32), id + "\n\n", strings.Repeat("g", 32)} {
		if err = os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = LoadConfigWithHome(moved); err == nil {
			t.Fatal("invalid ID accepted")
		}
	}
	if err = os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err = after.InitializeInstance(); err == nil || !strings.Contains(err.Error(), "instance-id") {
		t.Fatal(err)
	}
	if _, err = os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("replaced missing ID")
	}
}

func TestPlatformRoots(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SPROUT_HOME", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	data, err := DataHome("")
	cache, workspace, e := loadDirectoriesFrom(func(string) string { return "" })
	wantData, wantCache := "data", "cache"
	if runtime.GOOS == "darwin" {
		wantData = "Library/Application Support"
		wantCache = "Library/Caches"
	}
	if err != nil || e != nil || data != filepath.Join(root, wantData, "sprout") || cache != filepath.Join(root, wantCache, "sprout") || workspace != filepath.Join(root, ".sprout") {
		t.Fatal(data, cache, workspace, err, e)
	}
	for _, key := range []string{"SPROUT_CACHE_DIR", "SPROUT_WORKSPACE_DIR"} {
		if _, _, e = loadDirectoriesFrom(func(k string) string {
			if k == key {
				return "~/relative"
			}
			return root
		}); e == nil {
			t.Fatal(key)
		}
	}
}

func TestExplicitDirectoriesDoNotRequireAccountHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", "")
	t.Setenv("SPROUT_HOME", filepath.Join(root, "state"))
	t.Setenv("SPROUT_CACHE_DIR", filepath.Join(root, "cache"))
	t.Setenv("SPROUT_WORKSPACE_DIR", filepath.Join(root, "workspace"))
	t.Setenv("SPROUT_LISTEN", "127.0.0.1:0")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CacheRoot != filepath.Join(root, "cache") || cfg.WorkspaceDir != filepath.Join(root, "workspace") {
		t.Fatal("explicit directories were not preserved")
	}
}

func TestInstanceIDRejectsUnsafeFilesAndDetachedDatabase(t *testing.T) {
	home := t.TempDir()
	cfg := Config{Home: home, DatabasePath: filepath.Join(t.TempDir(), "external.db")}
	if err := os.WriteFile(cfg.DatabasePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.InitializeInstance(); err == nil {
		t.Fatal("database without an ID was accepted")
	}
	p := filepath.Join(home, "instance-id")
	if err := os.WriteFile(p, []byte(strings.Repeat("1", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReadInstanceID(); err == nil {
		t.Fatal("public ID file was accepted")
	}
	if err := os.Rename(p, p+".target"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p+".target", 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p+".target", p); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReadInstanceID(); err == nil {
		t.Fatal("ID symlink was accepted")
	}
}
