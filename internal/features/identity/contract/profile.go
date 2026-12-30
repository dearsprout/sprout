package contract

const DefaultName = "Sprout"

type Profile struct {
	Name        string `json:"name"`
	Character   string `json:"character,omitempty"`
	Vibe        string `json:"vibe,omitempty"`
	Emoji       string `json:"emoji,omitempty"`
	Tagline     string `json:"tagline,omitempty"`
	Description string `json:"description,omitempty"`
}

// PersonaMarkdown contains the user-authored text available to a new chat.
// Identity includes its Markdown body; structured display fields are separate.
type PersonaMarkdown struct {
	Identity string `json:"identity,omitempty"`
	Soul     string `json:"soul,omitempty"`
	User     string `json:"user,omitempty"`
	Memory   string `json:"memory,omitempty"`
	Agents   string `json:"agents,omitempty"`
}
