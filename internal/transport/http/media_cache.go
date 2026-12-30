package http

import (
	"net/http"
	"strings"
)

const (
	immutableMedia  = "private, max-age=31536000, immutable"
	revalidateMedia = "private, no-cache"
)

// GET and HEAD use weak comparison. Call only after confirming access and
// existence. Leave other preconditions to ServeContent where applicable.
func mediaUnchanged(r *http.Request, tag string) bool {
	for _, line := range r.Header.Values("If-None-Match") {
		for _, candidate := range strings.Split(line, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == tag {
				return true
			}
		}
	}
	return false
}
