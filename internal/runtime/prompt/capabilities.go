package prompt

import (
	"fmt"
	"strings"
)

// FilterTools renders flat capability sections from a captured prompt version.
// Comma-separated conditions are ANDed; !name matches an unavailable tool.
// Tool discovery and execution share the same role-derived allowlist.
func FilterTools(text string, available map[string]bool) (string, error) {
	const start, end = "<!-- tools:", "<!-- /tools -->"
	var out strings.Builder
	for {
		before, rest, found := strings.Cut(text, start)
		if strings.Contains(before, end) {
			return "", fmt.Errorf("unmatched prompt capability end")
		}
		out.WriteString(before)
		if !found {
			return out.String(), nil
		}
		names, rest, ok := strings.Cut(rest, " -->")
		if !ok || strings.TrimSpace(names) == "" {
			return "", fmt.Errorf("invalid prompt capability marker")
		}
		body, rest, ok := strings.Cut(rest, end)
		if !ok || strings.Contains(body, start) {
			return "", fmt.Errorf("unclosed or nested prompt capability section")
		}
		include := true
		for _, condition := range strings.Split(names, ",") {
			name := strings.TrimSpace(condition)
			negated := strings.HasPrefix(name, "!")
			if negated {
				name = strings.TrimPrefix(name, "!")
			}
			if name == "" || strings.ContainsAny(name, "! \t\r\n<>") {
				return "", fmt.Errorf("invalid prompt capability condition")
			}
			include = include && (available[name] != negated)
		}
		if include {
			out.WriteString(body)
		}
		text = rest
	}
}
