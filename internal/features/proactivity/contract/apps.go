package contract

import (
	"slices"
	"strings"
	"time"
)

// The model sees only live directory entries and excerpts from published state.
// Never use a program, a builder's private brief or an action as evidence.
const AppLimit = 12
const AppBudget = 12 << 10

type App struct {
	ID          string     `json:"id"`
	SessionID   string     `json:"sessionId,omitempty"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	State       string     `json:"state"`
	Content     string     `json:"content,omitempty"`
}

type AppCitation struct {
	AppID string `json:"appId"`
	Quote string `json:"quote"`
}

func (p Packet) AppCitationsValid(refs []AppCitation) bool {
	if len(refs) > 8 {
		return false
	}
	seen := map[AppCitation]bool{}
	for _, ref := range refs {
		if ref.AppID == "" || seen[ref] || !Text(ref.Quote, 2048) {
			return false
		}
		seen[ref] = true
		if !slices.ContainsFunc(p.Apps, func(s App) bool {
			return s.ID == ref.AppID && (strings.Contains(s.Title, ref.Quote) || strings.Contains(s.Description, ref.Quote) || strings.Contains(s.Content, ref.Quote))
		}) {
			return false
		}
	}
	return true
}
