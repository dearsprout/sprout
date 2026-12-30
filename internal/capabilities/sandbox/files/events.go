package files

type Event struct {
	ID              string `json:"id"`
	Seq             uint64 `json:"seq"`
	Type            string `json:"type"`
	Path            string `json:"path,omitempty"`
	Operation       string `json:"operation,omitempty"`
	RefreshRequired bool   `json:"refreshRequired,omitempty"`
}

type SubscribeRequest struct {
	ConnID string   `json:"connId"`
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
	Reset  bool     `json:"reset"`
}

type Rejected struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type Subscription struct {
	Subscribed  bool       `json:"subscribed"`
	ConnID      string     `json:"connId"`
	Paths       []string   `json:"paths"`
	Rejected    []Rejected `json:"rejected"`
	EventCursor string     `json:"eventCursor"`
}
