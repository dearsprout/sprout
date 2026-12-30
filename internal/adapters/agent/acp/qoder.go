package acp

import (
	"os"
	"path/filepath"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

func qoder(home string, s external.ThreadSpec) ([]string, error) {
	auth, err := privateDir(home, ".qoder/.auth")
	if err != nil {
		return nil, err
	}
	// Only the CLI may consume the login. Never link the directory, settings,
	// machine identifier, plugin cache or an IDE's state.
	user, err := os.UserHomeDir()
	if err != nil {
		return nil, external.Other
	}
	source := filepath.Join(user, ".qoder/.auth/user")
	if info, e := os.Lstat(source); e == nil && info.Mode().IsRegular() {
		if err := link(source, filepath.Join(auth, "user")); err != nil {
			return nil, err
		}
	}
	args := []string{"--acp", "--config-dir", filepath.Dir(auth), "--setting-sources", "", "--tools", "", "--permission-mode", "default", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--settings", `{"mcp":{"lazyLoad":false}}`}
	if s.Tools.URL != "" {
		args = append(args, "--allowed-mcp-server-names", "sprout", "--allowed-tools", "mcp__sprout__*")
	}
	if s.System != "" {
		args = append(args, "--system-prompt", s.System)
	}
	return args, nil
}
