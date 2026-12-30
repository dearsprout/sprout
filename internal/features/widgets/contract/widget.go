// Package contract defines the stored widget and its chat representation.
package contract

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

const (
	CreateHTML     = "widget.create"
	CreateHTMLFile = "widget.create_from_file"
	ReadHTML       = "widget.read"
	ReviseHTML     = "widget.revise"
	Present        = "widget.present"
	MaxHTML        = 1 << 20
	MaxState       = 64 << 10
)

type State struct {
	Value   json.RawMessage `json:"state"`
	Version int64           `json:"stateVersion"`
}

type Widget struct {
	ID           string `json:"id"`
	SessionID    string `json:"sessionId"`
	Kind         string `json:"kind"`
	HTML         string `json:"html"`
	DisplayText  string `json:"displayText"`
	FallbackText string `json:"fallbackText"`
	State
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (w Widget) Reference() chatdata.Card {
	return chatdata.Card{Kind: "widget", ID: w.ID, SessionID: w.SessionID, Title: w.DisplayText, Summary: w.FallbackText}
}

var token = regexp.MustCompile(`\[\[widget:([0-9a-f]{32})\]\]`)

func Token(id string) string { return "[[widget:" + id + "]]" }

func ValidID(id string) bool {
	return len(id) == 32 && token.MatchString(Token(id))
}

// IDs preserves placement order. The host resolves IDs against the current
// conversation before any reference can reach a renderer.
func IDs(text string) []string {
	var ids []string
	seen := make(map[string]bool)
	for _, m := range token.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			ids = append(ids, m[1])
			seen[m[1]] = true
		}
	}
	return ids
}

// Candidate is a session-verified placement, in token order.
type Candidate struct {
	Widget
	Shown bool
}

// Place leaves the first four explicit placements actionable. A prior
// presentation in the same run consumes the token without another card.
func Place(text string, candidates []Candidate) (string, []chatdata.Card) {
	var refs []chatdata.Card
	replacements := make(map[string]string)
	for _, candidate := range candidates {
		switch {
		case candidate.Shown:
			replacements[Token(candidate.ID)] = ""
		case len(refs) == chatdata.MaxMessageCards:
			replacements[Token(candidate.ID)] = candidate.FallbackText
		default:
			refs = append(refs, candidate.Reference())
		}
	}
	return substitute(text, replacements), refs
}

// PlainText supplies the body for quotes, search, notifications and forks.
// The event retains the actual inline placements for the originating chat.
func PlainText(text string, refs []chatdata.Card) string {
	if !strings.Contains(text, "[[widget:") {
		return text
	}
	labels := make(map[string]string)
	for _, ref := range refs {
		if ref.Kind == "widget" {
			label := ref.Summary
			if label == "" {
				label = ref.Title
			}
			labels[Token(ref.ID)] = label
		}
	}
	return substitute(text, labels)
}

func substitute(text string, labels map[string]string) string {
	if len(labels) == 0 {
		return text
	}
	return token.ReplaceAllStringFunc(text, func(s string) string {
		if label, ok := labels[s]; ok {
			labels[s] = ""
			return label
		}
		return s
	})
}
