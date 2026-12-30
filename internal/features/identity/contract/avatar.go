package contract

import (
	"encoding/hex"
	"strings"
)

// AvatarState describes the active appearance of this runtime's assistant.
type AvatarState struct {
	Job                      *AvatarJob `json:"-"`
	ActiveStem               string     `json:"activeStem"`
	ImagePath                string     `json:"imagePath"`
	DarkmodeImagePath        *string    `json:"darkmodeImagePath,omitempty"`
	ChatThemeColor           *string    `json:"chatThemeColor,omitempty"`
	ChatThemeColorOverride   *string    `json:"chatThemeColorOverride,omitempty"`
	Revision                 int64      `json:"revision"`
	UpdatedAtMS              int64      `json:"updatedAtMs"`
	WorkingImagePath         *string    `json:"-"`
	WorkingDarkmodeImagePath *string    `json:"-"`
}

// AvatarUpdate leaves nil fields untouched. An empty string clears a field.
type AvatarUpdate struct {
	ChatThemeColor           *string `json:"-"`
	MediaChanged             bool    `json:"-"`
	ExpectedRevision         *int64  `json:"-"`
	ActiveStem               *string `json:"activeStem,omitempty"`
	ImagePath                *string `json:"imagePath,omitempty"`
	DarkmodeImagePath        *string `json:"darkmodeImagePath,omitempty"`
	ChatThemeColorOverride   *string `json:"chatThemeColorOverride,omitempty"`
	WorkingImagePath         *string `json:"-"`
	WorkingDarkmodeImagePath *string `json:"-"`
}

// AppAccent uses the user's explicit choice first. An unset colour leaves
// both foreground and background to the app design system.
func (a AvatarState) AppAccent() string {
	for _, color := range []*string{a.ChatThemeColorOverride, a.ChatThemeColor} {
		if color != nil && len(*color) == 7 && (*color)[0] == '#' {
			if _, err := hex.DecodeString((*color)[1:]); err == nil {
				return strings.ToLower(*color)
			}
		}
	}
	return ""
}
