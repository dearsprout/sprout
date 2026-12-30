package contract

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type QuickReplyOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type QuickReplies struct {
	Options    []QuickReplyOption `json:"options"`
	SelectedID string             `json:"selectedId,omitempty"`
}

// ParseQuickReplies validates the whole offer before any option is published.
func ParseQuickReplies(raw json.RawMessage) (QuickReplies, error) {
	var texts []string
	if err := json.Unmarshal(raw, &texts); err != nil || len(texts) < 2 || len(texts) > 4 {
		return QuickReplies{}, errors.New("provide between 2 and 4 quick replies")
	}
	offer := QuickReplies{Options: make([]QuickReplyOption, 0, len(texts))}
	seen := make(map[string]bool, len(texts))
	for _, text := range texts {
		text = strings.TrimSpace(text)
		if text == "" || utf8.RuneCountInString(text) > 120 || strings.ContainsFunc(text, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
		}) {
			return QuickReplies{}, errors.New("each quick reply must contain 1 to 120 characters on one line")
		}
		if seen[text] {
			return QuickReplies{}, errors.New("quick replies must be distinct")
		}
		seen[text] = true
		offer.Options = append(offer.Options, QuickReplyOption{ID: recorderr.NewID(), Text: text})
	}
	return offer, nil
}
