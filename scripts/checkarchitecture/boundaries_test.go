package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

func TestLayerBoundaries(t *testing.T) {
	cases := []struct{ from, to string }{
		{"features/chat", "adapters/sqlite"},
		{"features/feed", "adapters/search/gdelt"},
		{"adapters/search/rss", "shared/publicweb"},
		{"adapters/search/hn", "adapters/network"},
		{"adapters/search/github", "adapters/search/rss"},
		{"registry", "adapters/search"},
		{"adapters/search/arxiv", "runtime/agent"},
		{"config", "adapters/model"},
		{"config", "features/chat/contract"},
		{"adapters/realtime", "features/voice"},
		{"adapters/notification", "features/notifications/contract/private"},
		{"adapters/realtime", "features/voice/catalog"},
		{"adapters/sqlite/feed", "adapters/realtime"},
		{"adapters/connector/mail", "adapters/connector"},
		{"adapters/connector/cli", "adapters/connector/services"},
		{"adapters/connector/internal/auth", "adapters/connector/mail"},
		{"adapters/connector/internal/guard", "adapters/connector/internal/auth"},
		{"adapters/realtime", "capabilities/browser"},
		{"adapters/realtime", "runtime/agent/internal"},
		{"runtime/job", "features/work/contract"},
		{"runtime/agent", "runtime/engine/builtin"},
		{"runtime/agent/retry", "runtime/engine/dispatch"},
		{"runtime/engine/dispatch", "runtime/engine/builtin"},
		{"runtime/engine/dispatch", "runtime/engine/external"},
		{"runtime/engine/external", "runtime/engine/builtin"},
		{"runtime/engine/external", "shared/math"},
		{"runtime/engine/external", "runtime/subagent"},
		{"adapters/agent/toolserver", "runtime/tool"},
		{"adapters/agent/codex", "adapters/agent/toolserver"},
		{"adapters/agent/acp", "adapters/agent/codex"},
		{"adapters/agent/internal/stdio", "adapters/agent/acp"},
		{"adapters/agent/acp", "shared/procgroup"},
		{"adapters/agent/toolserver", "adapters/agent/internal/stdio"},
		{"adapters/sqlite", "runtime/engine/external"},
		{"features/x", "runtime/engine/external"},
		{"runtime/agent", "runtime/engine/external"},
		{"features/x", "runtime/engine/builtin"},
		{"security/review", "runtime/engine/builtin"},
		{"capabilities/web", "runtime/engine/builtin"},
		{"adapters/model", "runtime/engine/builtin"},
		{"transport/http", "runtime/engine/builtin"},
		{"capabilities/connector", "capabilities/skill"},
		{"features/apps", "features/feed/tools"},
		{"features/assistant", "features/chat"},
		{"features/feed", "features/tools"},
		{"bootstrap", "features/tool"},
		{"features/feed", "features/tool/tools"},
		{"features/tool/dispatch", "features/web/tools"},
		{"features/feed/contract", "features/goals"},
		{"features/feed", "registry"},
		{"config", "registry"},
		{"registry", "features/assistant"},
		{"registry", "capabilities/browser"},
		{"shared/math", "features/work/contract"},
		{"transport/http", "adapters/sqlite"},
		{"transport/http", "capabilities/browser"},
		{"transport/http", "security/review/permission"},
		{"transport/http", "features/chat/private"},
		{"transport/cli", "runtime/agent"},
	}
	for _, tc := range cases {
		t.Run(tc.from+"->"+tc.to, func(t *testing.T) {
			if importViolation(internal+tc.from, internal+tc.to) == "" {
				t.Fatal("invalid dependency accepted")
			}
		})
	}
	if importViolation(root+"cmd/client", internal+"adapters/model") == "" {
		t.Fatal("command imported a driver")
	}
	for _, dir := range []string{"store", "features/chat/state", "extensions", "capabilities/automation"} {
		if importViolation(internal+"bootstrap", internal+dir) == "" {
			t.Fatal("retired package accepted", dir)
		}
	}
	for _, src := range []string{"capabilities/web", "adapters/search/rss", "runtime/job", "capabilities/sandbox/files", "capabilities/skill"} {
		for _, dep := range []string{"os", "os/exec", "net", "database/sql", "net/http", "net/http/httptest", "golang.org/x/sys/unix", "syscall", "io/ioutil"} {
			if importViolation(internal+src, dep) == "" {
				t.Errorf("%s accepted %s", src, dep)
			}
		}
		for _, dep := range []string{"io", "io/fs", "encoding/json", "net/url", "mime", "crypto/sha256"} {
			if err := importViolation(internal+src, dep); err != "" {
				t.Error(src, dep, err)
			}
		}
	}
	for _, pair := range [][2]string{{"adapters/agent/internal/stdio", "shared/procgroup"}, {"adapters/agent/acp", "adapters/agent/internal/stdio"}, {"adapters/agent/codex", "adapters/agent/internal/stdio"}, {"runtime/engine/external", "runtime/agent/retry"}, {"adapters/agent/toolserver", "runtime/engine/external"}, {"bootstrap", "runtime/engine/external"}, {"bootstrap", "adapters/agent/toolserver"}, {"runtime/engine/builtin", "runtime/agent"}, {"runtime/engine/dispatch", "runtime/agent"}, {"bootstrap", "runtime/engine/builtin"}, {"adapters/search/hn", "capabilities/web"}, {"bootstrap", "adapters/search/hn"}, {"bootstrap", "registry"}, {"bootstrap", "adapters/sqlite"}, {"adapters/sqlite/chat", "adapters/sqlite/common"}, {"adapters/realtime", "features/voice/contract"}, {"transport/http", "features/browser/api"}, {"transport/http", "features/icons"}} {
		if err := importViolation(internal+pair[0], internal+pair[1]); err != "" {
			t.Error(pair, err)
		}
	}
}

func TestConnectorDriverBoundaries(t *testing.T) {
	for _, pair := range [][2]string{
		{"bootstrap", "adapters/connector/mail"},
		{"adapters/connector", "adapters/connector/remote"},
		{"adapters/connector/cli", "adapters/connector/internal/auth"},
		{"adapters/connector/services", "adapters/connector/internal/guard"},
		{"adapters/connector/remote", "adapters/connector/internal/manifest"},
	} {
		if err := importViolation(internal+pair[0], internal+pair[1]); err != "" {
			t.Error(pair, err)
		}
	}
}

func TestResolvedPortBoundaries(t *testing.T) {
	for _, tc := range []struct{ src, dep, body, want string }{
		{"shared/clock", "", "type Session struct{}", "product vocabulary"},
		{"adapters/model", "runtime/llm", "var _ = alias.NewClient", "outside public port"},
		{"adapters/sqlite", "capabilities/skill", "type Local = alias.Catalog", "concrete service"},
		{"registry", "capabilities/skill", "var _ = alias.NewClient", "outside public port"},
		{"transport/http", "features/identity", "var _ = alias.NewClient", "outside public port"},
		{"transport/http", "features/icons", "var _ = alias.NewClient", "outside public port"},
		{"transport/http", "features/voice/catalog", "var _ = alias.NewClient", "outside public port"},
	} {
		t.Run(tc.src+tc.dep, func(t *testing.T) {
			set := token.NewFileSet()
			deps := fixtures{}
			source := "package fixture;"
			if tc.dep != "" {
				path := internal + tc.dep
				f, err := parser.ParseFile(set, "service.go", "package service;type Catalog struct{};func NewClient(){}", 0)
				if err != nil {
					t.Fatal(err)
				}
				p, err := (&types.Config{}).Check(path, set, []*ast.File{f}, nil)
				if err != nil {
					t.Fatal(err)
				}
				deps[path] = p
				source += "import alias \"" + path + "\";"
			}
			f, err := parser.ParseFile(set, "fixture.go", source+tc.body, 0)
			if err != nil {
				t.Fatal(err)
			}
			c := checker{fset: set}
			if err := c.check(internal+tc.src, []*ast.File{f}, deps); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(c.errors, "\n"), tc.want) {
				t.Fatalf("%v, want %s", c.errors, tc.want)
			}
		})
	}
}
