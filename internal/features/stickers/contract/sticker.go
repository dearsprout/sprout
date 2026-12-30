package contract

import (
	"errors"
	"regexp"
	"time"
)

const MaxInput = 12 << 20
const MaxAnimated = 5 << 20
const Size = 512

var ErrNotFound = errors.New("sticker_not_found")
var idPattern = regexp.MustCompile("^[a-f0-9]{32}$")

func ValidID(id string) bool { return idPattern.MatchString(id) }

type Sticker struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Favorite    bool      `json:"favorite"`
	CreatedBy   string    `json:"createdBy"`
	MediaType   string    `json:"mediaType"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	Animated    bool      `json:"animated"`
	Describing  bool      `json:"describing"`
	CreatedAt   time.Time `json:"createdAt"`
}

type StickerChange struct {
	Favorite    *bool   `json:"favorite,omitempty"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
}

type StickerSource struct {
	SessionID  string `json:"sessionId"`
	ArtifactID string `json:"artifactId"`
}
