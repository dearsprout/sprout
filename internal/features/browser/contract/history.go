package contract

import "time"

// BrowserHistory is a read-only directory. The owning session's window
// endpoint remains the only source of live state and permitted actions.
type BrowserHistory struct {
	Seq        int64           `json:"seq"`
	Available  bool            `json:"available"`
	CanCreate  bool            `json:"canCreate"`
	Runs       []BrowserRecord `json:"runs"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

type BrowserRecord struct {
	ID               string    `json:"id"`
	SessionID        string    `json:"sessionId"`
	SessionTitle     string    `json:"sessionTitle"`
	SessionKind      string    `json:"sessionKind"`
	SessionArchived  bool      `json:"sessionArchived"`
	Title            string    `json:"title"`
	Runtime          string    `json:"runtime"`
	Status           string    `json:"status"`
	PreviewAvailable bool      `json:"previewAvailable"`
	Revision         int64     `json:"revision"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}
