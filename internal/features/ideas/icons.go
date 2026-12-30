package ideas

import (
	"slices"

	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

// ResolveIcon assigns the display name at publication.
func ResolveIcon(card ideasdata.Summary) string {
	if icons.Valid(card.Icon) {
		return card.Icon
	}
	if name, _ := icons.MatchFields(card.Title, card.Summary); name != "" {
		return name
	}
	return "light_bulb"
}

// Preparation is a single JSON observation without file tools. Supply a
// bounded selection of catalogue names from the already visible topics.
func IconCandidates(topics []string) []string {
	names := []string{"light_bulb", "open_book", "books", "inbox_tray", "credit_card", "seedling", "bell", "studio_microphone", "puzzle_piece", "sun"}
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
