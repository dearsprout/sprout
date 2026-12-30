package feed

import (
	"slices"
	"strings"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
)

// ResolveIcon chooses the icon saved with a post or Wire item.
func ResolveIcon(topic string, draft feeddata.Draft) string {
	if name := string(draft.Icon); icons.Valid(name) {
		return name
	}
	name, specific := icons.MatchFields(draft.Title, strings.Join([]string{topic, draft.Category, draft.Kicker}, " "))
	if specific {
		return name
	}
	body := []rune(strings.TrimSpace(draft.Body))
	if other, ok := icons.Match(string(body[:min(len(body), 160)])); ok || name == "" {
		name = other
	}
	if name != "" {
		return name
	}
	return "newspaper"
}

// Give writers a small selection from their assignment and the public topics.
func IconCandidates(topics ...string) []string {
	names := []string{"newspaper", "globe_showing_asia_australia", "robot", "laptop", "mobile_phone", "rocket", "microscope", "bar_chart", "money_bag", "open_book", "clapper_board", "trophy"}
	for _, topic := range topics {
		if len(names) >= 20 {
			break
		}
		if name, ok := icons.Match(topic); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}
