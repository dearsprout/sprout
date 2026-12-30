package contract

import (
	"encoding/json"
	"regexp"
	"strings"

	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type Record struct {
	Sticker
	SHA256   string
	Attempts int
}

func (s Sticker) Reference() chat.Card {
	return chat.Card{Kind: "sticker", ID: s.ID, Title: s.Title, Summary: s.Description, MediaType: s.MediaType, Width: s.Width, Height: s.Height}
}

func Token(id string) string { return "[[sticker:" + id + "]]" }

func Label(title string) string { return "[表情包] " + title }

// A malformed or unfinished marker must not escape the publication boundary.
var marker = regexp.MustCompile(`(?i)\[\[sticker:[^\]\[\r\n]*\]?\]?`)

func Replace(text string, fn func(id string) string) string {
	return marker.ReplaceAllStringFunc(text, func(token string) string {
		id := strings.TrimSuffix(strings.TrimPrefix(token, "[[sticker:"), "]]")
		if !ValidID(id) || Token(id) != token {
			return ""
		}
		return fn(id)
	})
}

func Strip(text string) string { return Replace(text, func(string) string { return "" }) }

func PlainText(text string, refs []chat.Card) string {
	return Replace(text, func(id string) string {
		for _, r := range refs {
			if r.Kind == "sticker" && r.ID == id {
				return Label(r.Title)
			}
		}
		return ""
	})
}

func UserBody(text, id string) string {
	if id == "" {
		return text
	}
	return strings.TrimSpace(Strip(text) + "\n" + Token(id))
}

type Metadata struct {
	ID          string `json:"sticker_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

func MetadataFor(ref chat.Card) Metadata {
	return Metadata{ref.ID, ref.Title, ref.Summary}
}

func (m Metadata) Quoted() string {
	b, _ := json.Marshal(m)
	return string(b)
}

func InputText(text string, ref chat.Card) string {
	return strings.TrimSpace(text + "\n" + MetadataFor(ref).Quoted())
}

// The internal reference survives a checkpoint. Only the current run creates
// it, never the ordinary transcript projection or a user-supplied marker.
const PreviewType = "application/vnd.sprout.sticker"

func (m Metadata) WithPreview(refs []media.Attachment) []media.Attachment {
	if m.Description != "" {
		return refs
	}
	for _, ref := range refs {
		if ref.MediaType == PreviewType && ref.ID == m.ID {
			return refs
		}
	}
	return append(refs, media.Attachment{ID: m.ID, MediaType: PreviewType})
}
