package editorial

import (
	"strings"
	"testing"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func TestFeedCurationScope(t *testing.T) {
	for _, role := range []string{"assignment_desk", "pulse_picker", "editor", "wire_desk", "bureau", "correspondent"} {
		s := instructions(t.Context(), role)
		if role == "editor" {
			s = instructions(t.Context(), role, "select")
		}
		auto := role == "assignment_desk" || role == "pulse_picker" || role == "editor"
		if strings.Contains(s, promptdata.Block("feed/cadence")) != auto ||
			strings.Contains(s, promptdata.Block("feed/curation")) != (auto || role == "wire_desk") ||
			strings.Contains(s, promptdata.Block("shared/scene-discovery")) {
			t.Errorf("unexpected curation scope for %s", role)
		}
	}
}
