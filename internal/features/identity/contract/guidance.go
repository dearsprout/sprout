package contract

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func PersonaGuidance(ctx context.Context, notes PersonaMarkdown) string {
	notes.Identity = personaText(notes.Identity)
	notes.Soul = personaText(notes.Soul)
	notes.User = personaText(notes.User)
	notes.Memory = personaText(notes.Memory)
	notes.Agents = personaText(notes.Agents)
	if notes == (PersonaMarkdown{}) {
		return ""
	}
	data, err := json.Marshal(notes)
	if err != nil {
		return ""
	}
	return promptdata.Resolve(ctx, "session/persona-guidance") +
		"<persona_documents>\n" + string(data) + "\n</persona_documents>\n"
}

func personaText(text string) string {
	const maxBytes = 8 << 10
	text = VisiblePersonaText(text)
	if len(text) <= maxBytes {
		return text
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

func ProfileJSON(profile Profile) []byte {
	name := identityField(profile.Name, 60)
	if name == "" {
		name = DefaultName
	}
	data, err := json.Marshal(Profile{
		Name:      name,
		Character: identityField(profile.Character, 120),
		Vibe:      identityField(profile.Vibe, 120),
		Emoji:     identityField(profile.Emoji, 16),
	})
	if err != nil {
		return []byte(`{"name":"Sprout"}`)
	}
	return data
}

func identityField(value string, limit int) string {
	value = strings.TrimSpace(value)
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return ""
	}
	return value
}

// VisiblePersonaText leaves template comments out of model inputs.
func VisiblePersonaText(text string) string {
	var visible strings.Builder
	for {
		before, comment, found := strings.Cut(text, "<!--")
		visible.WriteString(before)
		if !found {
			break
		}
		_, rest, closed := strings.Cut(comment, "-->")
		if !closed {
			break
		}
		text = rest
	}
	return strings.TrimSpace(visible.String())
}
