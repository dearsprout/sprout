package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"path"
	"strings"

	"github.com/dearsprout/sprout/internal/shared/network"
)

// TargetKey compares actual navigation targets without handing query values to
// another worker. Keep distinct search queries, ignore fragments and trackers.
func TargetKey(raw string) string {
	origin := network.Origin(raw)
	if origin == "" {
		return ""
	}
	u, _ := url.Parse(raw)
	query := u.Query()
	for k := range query {
		if strings.HasPrefix(strings.ToLower(k), "utm_") || k == "gclid" || k == "fbclid" {
			query.Del(k)
		}
	}
	sum := sha256.Sum256([]byte(origin + path.Clean("/"+u.Path) + "?" + query.Encode()))
	return hex.EncodeToString(sum[:])
}
