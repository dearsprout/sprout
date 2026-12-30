package contract

// Only host-confirmed receipt fields may cross into the next turn.
type RecentAction struct {
	RunID  string `json:"-"`
	Tool   string `json:"tool"`
	ID     string `json:"id,omitempty"`
	Status string `json:"status"`
	Effect bool   `json:"effect"`
}
