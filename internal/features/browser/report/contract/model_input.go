package contract

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ParseModelInput admits only two lossless envelope repairs. Stored reports
// still use strict Parse; callers retain the original model call for replay.
// This policy must not be applied to tools that perform external actions.
func ParseModelInput(raw string) (Report, string, error) {
	report, originalErr := parse(raw, false)
	if originalErr == nil {
		return report, "", nil
	}
	if !utf8.ValidString(raw) || len(raw) > 6*MaxSummaryBytes+1024 {
		return Report{}, "", originalErr
	}
	candidate := strings.TrimSpace(raw)
	repair := ""
	for _, opening := range []string{"```json\n", "```\n", "```json\r\n", "```\r\n"} {
		if strings.HasPrefix(candidate, opening) && strings.HasSuffix(candidate, "\n```") {
			candidate = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(candidate, opening), "\n```"))
			repair = "code_fence"
			break
		}
	}
	// Decode exactly one complete value. Never repair quotes, escapes, commas,
	// truncated objects, multiple objects, or text before/after the report.
	decoder := json.NewDecoder(strings.NewReader(candidate))
	var value json.RawMessage
	if err := decoder.Decode(&value); err != nil {
		return Report{}, "", originalErr
	}
	tail := strings.TrimSpace(candidate[decoder.InputOffset():])
	if tail == "}" && strings.HasPrefix(strings.TrimSpace(string(value)), "{") {
		candidate = string(value)
		if repair != "" {
			repair += "+"
		}
		repair += "extra_closing_brace"
	} else if tail != "" {
		return Report{}, "", originalErr
	}
	if repair == "" {
		return Report{}, "", originalErr
	}
	// Keep duplicate-key, unknown-field, enum and summary validation intact.
	report, err := parse(candidate, false)
	if err != nil {
		return Report{}, "", err
	}
	return report, repair, nil
}
