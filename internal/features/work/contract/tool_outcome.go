package contract

import (
	"crypto/sha256"
	"strconv"
)

// ToolExecutionDigest identifies one local occurrence of a provider tool call.
// Work, round and call identity always participate in the digest.
func ToolExecutionDigest(workID, callID string, round int) [sha256.Size]byte {
	key := "\x00" + strconv.Itoa(round) + "\x00" + workID + "\x00" + callID
	return sha256.Sum256([]byte(key))
}
