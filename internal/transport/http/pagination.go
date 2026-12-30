package http

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
)

// Transport cursors never grant access. The store still validates the target,
// range and revision on every read.
func pageCursor(value any) string {
	body, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(body)
}

func parseCursor(raw string, into any) bool {
	if len(raw) > 4096 {
		return false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	return err == nil && json.Unmarshal(data, into) == nil && pageCursor(into) == raw
}

func pageLimit(query url.Values, fallback, maximum int) (int, bool) {
	if !query.Has("limit") {
		return fallback, true
	}
	n, err := strconv.Atoi(query.Get("limit"))
	return n, err == nil && n > 0 && n <= maximum && len(query["limit"]) == 1
}
