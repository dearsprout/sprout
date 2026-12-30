package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/runtime/tool"
)

const InvokeConnector = "connector.invoke"

// ReadDigest binds the protected response to the exact scheduled call and
// the host's account, credential and permission revision at dispatch.
func ReadDigest(session, run string, call tool.Call, plan [32]byte, body string) string {
	raw, _ := json.Marshal([]any{session, run, call.Step, call.ID, call.Name, call.Arguments, plan, body})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
