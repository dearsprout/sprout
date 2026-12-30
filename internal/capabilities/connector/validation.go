package connector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
)

var validID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func packageSyncDigest(value any) string {
	wire, _ := json.Marshal(value)
	digest := sha256.Sum256(wire)
	return hex.EncodeToString(digest[:])
}
