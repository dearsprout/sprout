package acp

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

// The ACP extension advertises append only. Select a private primary agent
// instead: its body supplies the system instructions and it has no default
// tools or sections. Inherit only this home's own guard and the per-run MCP.
func antigravity(home string, s external.ThreadSpec) ([]string, error) {
	agents, err := privateDir(home, ".gemini/config/agents")
	if err != nil {
		return nil, err
	}
	cli, err := privateDir(home, ".gemini/antigravity-cli")
	if err != nil {
		return nil, err
	}
	// macOS locates the login keychain below HOME, and the CLI keeps its
	// login there. Expose that directory only; the CLI reads its own entry.
	library, err := privateDir(home, "Library")
	if err != nil {
		return nil, err
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return nil, external.Other
	}
	if err := link(filepath.Join(user, "Library/Keychains"), filepath.Join(library, "Keychains")); err != nil {
		return nil, err
	}
	const header = `---
name: sprout
description: Sprout
mainAgent: true
subagent: false
commandExecutionPolicy: "off"
excludeDefaultComponents: true
tools: []
inheritCustomizations: true
`
	body := header + "inheritMcp: false\n"
	allow := []string{}
	guard := `/usr/bin/printf '%s\n' '{"decision":"deny"}'`
	if s.Tools.URL != "" {
		body = header + "inheritMcp: true\n"
		allow = append(allow, "mcp(sprout/*)")
		// Check structured hook input, never the title or a string in Arguments.
		// agy ignores a failed hook. Always print a valid decision, even if
		// jq is unavailable or the CLI changes the payload.
		const check = `length == 1 and (.[0].toolCall | .name == "call_mcp_tool" and ` +
			`.args.ServerName == "sprout" and (.args.ToolName | type == "string" and length > 0))`
		guard = `if /usr/bin/jq -es '` + check + `' >/dev/null 2>&1; then /usr/bin/printf '%s\n' '{"decision":"allow"}'; else ` + guard + `; fi`
	}
	body += "---\n" + s.System
	// The CLI's lazy MCP catalog normally relies on default instructions
	// and local schema reads. Neither is enabled here. Send only the active
	// declarations, including the exact transport names, never the endpoint.
	if s.Tools.URL != "" && s.Tools.List != nil && s.Tools.WireName != nil {
		var tools []object
		for _, d := range s.Tools.List() {
			tools = append(tools, object{"name": d.Name, "description": d.Description,
				"ServerName": "sprout", "ToolName": s.Tools.WireName(d.Name), "ArgumentsSchema": d.Parameters})
		}
		catalog, err := json.Marshal(object{"call_mcp_tool": tools})
		if err != nil {
			return nil, external.Other
		}
		body += "\n\n" + string(catalog)
	}
	permissions := object{"allow": allow, "deny": []string{"command(*)", "read_file(*)", "write_file(*)", "read_url(*)", "execute_url(*)"}}
	settings, _ := json.Marshal(object{"permissions": permissions, "disableSlashCommands": true})
	hooks, _ := json.Marshal(object{"sprout": object{"PreToolUse": []object{{
		"matcher": ".*",
		"hooks":   []object{{"type": "command", "command": guard}},
	}}}})
	for path, b := range map[string][]byte{
		filepath.Join(agents, "sprout.md"):                []byte(body),
		filepath.Join(cli, "settings.json"):               settings,
		filepath.Join(filepath.Dir(agents), "hooks.json"): hooks,
	} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, external.Other
		}
		if err := writeNew(path, b); err != nil {
			return nil, external.Other
		}
	}
	return []string{"acp", "--agent", "sprout", "--gemini-dir", ".gemini", "--app-data-dir", "antigravity-cli", "--disable-telemetry", "--include-default-customizations=false", "--sandbox", "--log-file", os.DevNull}, nil
}

// agy identifies lazy MCP calls by name and structured arguments. ACP
// updates may omit unchanged fields, but must refer to this turn's call.
func sproutCall(calls map[string]string, u sessionUpdate) bool {
	if u.ToolCallID == "" || u.Name != "" && u.Name != "call_mcp_tool" {
		return false
	}
	tool := calls[u.ToolCallID]
	if u.SessionUpdate == "tool_call" {
		if u.Name == "" || tool != "" {
			return false
		}
	} else if tool == "" {
		return false
	}
	for _, data := range []json.RawMessage{u.Args, u.RawInput} {
		if len(data) == 0 {
			continue
		}
		var a struct{ ServerName, ToolName string }
		if json.Unmarshal(data, &a) != nil || a.ServerName != "sprout" || a.ToolName == "" || tool != "" && tool != a.ToolName {
			return false
		}
		tool = a.ToolName
	}
	if tool == "" {
		return false
	}
	calls[u.ToolCallID] = tool
	return true
}
