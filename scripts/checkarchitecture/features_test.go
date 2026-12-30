package main

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFeatureConsumers(t *testing.T) {
	dir := t.TempDir()
	put := func(path, src string) {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package fixture\n"+src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deps := "import (\n x \"" + internal + "features/goals/private\"\n _ \"" + internal + "features/work/contract\"\n _ \"" + internal + "features/goals/contract\"\n)"
	check := func(want string) {
		t.Helper()
		c := checker{fset: token.NewFileSet()}
		if err := c.checkFeatureImports(dir); err != nil {
			t.Fatal(err)
		}
		if want == "" && len(c.errors) != 0 || want != "" && (len(c.errors) != 1 || !strings.Contains(c.errors[0], want)) {
			t.Fatalf("expected %q; got %v", want, c.errors)
		}
	}
	for _, path := range []string{"goals/owner.go", "feed/reader.go", "feed/editor/other.go", "chat/use.go", "apps/fixture_test.go"} {
		put(path, deps)
	}
	check("")
	put("apps/use_windows.go", deps)
	check("features/goals/private: implementation imported by 3 other domains (apps, chat, feed)")
	put("apps/use_windows.go", "")
	put("prompts/blocks/bypass.go", "func run(){}")
	check("only embedded files")
}
