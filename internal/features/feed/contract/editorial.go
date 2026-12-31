package contract

import (
	"encoding/hex"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
)

// Published is transcribed from the source. VerifiedAt records the reading
// context in which the citation URL was observed.
type Source struct {
	URL        string    `json:"url"`
	Title      string    `json:"title,omitempty"`
	Published  string    `json:"published,omitempty"`
	VerifiedAt time.Time `json:"verifiedAt"`
}

// Drafts supply titles, source dates and body copy. The host attaches stored
// media IDs, reader context references and the observation timestamp.
type Editorial struct {
	ExtraImageIDs []string    `json:"extraImageIds,omitempty"`
	CoverID       string      `json:"coverId,omitempty"`
	Kicker        string      `json:"kicker,omitempty"`
	Sources       []Source    `json:"sources,omitempty"`
	ActBy         *time.Time  `json:"actBy,omitempty"`
	Actionable    bool        `json:"actionable,omitempty"`
	GroundedIn    []Grounding `json:"groundedIn,omitempty"`
}

type Grounding struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func (e Editorial) Normalize(sourceURL string) (Editorial, error) {
	e.Kicker = strings.TrimSpace(e.Kicker)
	if e.Kicker != "" && !ValidText(e.Kicker, 60) || len(e.Sources) > 5 || len(e.GroundedIn) > 6 {
		return Editorial{}, recorderr.ErrInvalid
	}
	if len(e.ExtraImageIDs) > 2 || len(e.ExtraImageIDs) > 0 && e.CoverID == "" {
		return Editorial{}, recorderr.ErrInvalid
	}
	seen := map[string]bool{e.CoverID: true}
	for _, id := range e.ExtraImageIDs {
		digest, err := hex.DecodeString(id)
		if err != nil || len(digest) != 32 || seen[id] {
			return Editorial{}, recorderr.ErrInvalid
		}
		seen[id] = true
	}
	if e.CoverID != "" {
		digest, err := hex.DecodeString(e.CoverID)
		if err != nil || len(digest) != 32 || len(e.Sources) == 0 {
			return Editorial{}, recorderr.ErrInvalid
		}
	}
	for i, src := range e.Sources {
		if !ValidSourceURL(src.URL) || src.Title != "" && !ValidText(src.Title, 240) ||
			src.Published != "" && !ValidText(src.Published, 160) || src.VerifiedAt.IsZero() ||
			i == 0 && src.URL != sourceURL {
			return Editorial{}, recorderr.ErrInvalid
		}
	}
	if e.ActBy != nil && (e.ActBy.IsZero() || !e.Actionable) {
		return Editorial{}, recorderr.ErrInvalid
	}
	for _, ref := range e.GroundedIn {
		if ref.Kind != "goal" || !validReferenceID(ref.ID) {
			return Editorial{}, recorderr.ErrInvalid
		}
	}
	return e, nil
}
