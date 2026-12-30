package contract

import (
	"strings"
	"time"
	"unicode/utf8"
)

type ReactionReference struct {
	MessageID string `json:"messageId"`
	Emoji     string `json:"emoji"`
}

// MessageReaction is one participant's current emoji on a message.
type MessageReaction struct {
	Actor string `json:"actor"`
	Emoji string `json:"emoji"`
}

// MessageSearchHit locates a visible message for search results.
type MessageSearchHit struct {
	Icon         *AppIcon    `json:"icon"`
	SessionID    string      `json:"sessionId"`
	SessionTitle string      `json:"sessionTitle"`
	SessionKind  SessionKind `json:"sessionKind"`
	IsPrimary    bool        `json:"isPrimary"`
	MessageID    string      `json:"messageId"`
	Role         string      `json:"role"`
	ReplyTo      *ReplyTo    `json:"replyTo,omitempty"`
	Cards        []Card      `json:"cards,omitempty"`
	Snippet      string      `json:"snippet"`
	CreatedAt    time.Time   `json:"createdAt"`
}

// MaxReactionLength bounds the stored emoji sequence in runes.
const MaxReactionLength = 16

// ValidReaction accepts an empty value (clear) or a short emoji sequence without whitespace.
func ValidReaction(emoji string) bool {
	if emoji == "" {
		return true
	}
	n := utf8.RuneCountInString(emoji)
	return utf8.ValidString(emoji) && n <= MaxReactionLength && strings.TrimSpace(emoji) == emoji &&
		!strings.ContainsAny(emoji, " \t\r\n")
}

// MessageSnippet returns a single-line excerpt around the first case-insensitive match.
func MessageSnippet(body, query string, radius int) string {
	text := []rune(strings.Join(strings.Fields(body), " "))
	needle := []rune(strings.ToLower(strings.Join(strings.Fields(query), " ")))
	lower := []rune(strings.ToLower(string(text)))
	at := 0
	if len(needle) > 0 && len(lower) == len(text) {
		for i := 0; i+len(needle) <= len(lower); i++ {
			if string(lower[i:i+len(needle)]) == string(needle) {
				at = i
				break
			}
		}
	}
	start := max(0, at-radius)
	end := min(len(text), at+len(needle)+radius)
	snippet := string(text[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(text) {
		snippet += "…"
	}
	return snippet
}
