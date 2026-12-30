// Package contract defines the instance preference and the chat snapshot.
package contract

type Selection struct {
	SkinID       string `json:"skinId"`
	BubbleSource string `json:"bubbleSource"`
}

type State struct {
	Revision int64  `json:"revision"`
	Catalog  string `json:"catalog"`
	Selection
}

func (s *State) Defaults() {
	if s.SkinID == "" {
		s.SkinID = "classic"
		s.BubbleSource = "avatar"
	}
}

func (s *State) Override(color string) {
	if color != "" {
		s.BubbleSource = "custom"
	} else if s.BubbleSource == "custom" {
		s.BubbleSource = "avatar"
	}
}

type Card struct {
	SkinID               string `json:"skinId"`
	Name                 string `json:"name"`
	PreviousSkinID       string `json:"previousSkinId,omitempty"`
	PreviousName         string `json:"previousName,omitempty"`
	PreviousBubbleSource string `json:"previousBubbleSource,omitempty"`
}
