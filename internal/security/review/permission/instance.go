package permission

import (
	"crypto/sha256"
	"encoding/json"
	"time"
)

const PreapprovalMaxSeconds = 600

// InstanceDigest binds both the proposed changes and the exact card text.
// A changed revision, connector binding or target requires a new decision.
func (a Action) InstanceDigest(session, work, key, args string) [32]byte {
	b, _ := json.Marshal([]any{session, work, key, a.Name, args, a.CardTitle, a.Summary, a.Preapproval})
	return sha256.Sum256(b)
}

type Grant struct {
	ID        string    `json:"id"`
	WorkID    string    `json:"work_id"`
	Operation string    `json:"operation"`
	ExpiresAt time.Time `json:"expires_at"`
}

type WindowGrant struct {
	ID        string    `json:"id"`
	Origin    string    `json:"origin"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Setup actions use the foreground level. Other instance actions remain UI-only.
func (a Action) Setup() bool {
	return a.Category == Instance && SetupTool(a.Name)
}

func SetupTool(name string) bool {
	return name == "setup.set_model" || name == "setup.install" || name == "setup.set_https"
}
