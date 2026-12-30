package contract

type Item struct {
	ID                string `json:"item"`
	Name              string `json:"name"`
	Version           string `json:"version"`
	Source            string `json:"source"`
	Supported         bool   `json:"supported"`
	State             string `json:"state"`
	Bytes             int64  `json:"bytes"`
	Downloaded        int64  `json:"downloaded_bytes"`
	RequiresSelection bool   `json:"requires_selection,omitempty"`
	Reason            string `json:"reason,omitempty"`
}

type Program struct {
	Connector string `json:"connector"`
	Command   string `json:"command"`
	Installed bool   `json:"installed"`
	Install   *Item  `json:"-"`
}

// These waits have no message card. The host records the first terminal
// observation even if the parent is still composing its reply.
const InstallWaitPrefix = "install:"

type InstallWait struct {
	WorkID string
	ItemID string
	Result InstallResult
}

type InstallResult struct {
	Item   string `json:"item"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}
