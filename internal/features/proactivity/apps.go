package proactivity

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// Include scalar progress fields and both ends of lists. A page can store
// episodes in either order. Limit depth, breadth and text before encoding.
func appExcerpt(value any, depth int) any {
	switch v := value.(type) {
	case map[string]any:
		if depth >= 4 {
			return nil
		}
		keys := make([]string, 0, len(v))
		for key := range v {
			switch strings.ToLower(key) {
			case "token", "secret", "password", "authorization", "cookie", "apikey", "api_key", "access_token", "refresh_token":
				continue
			}
			if len(key) <= 80 {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		out := make(map[string]any)
		for _, key := range keys[:min(16, len(keys))] {
			if item := appExcerpt(v[key], depth+1); item != nil {
				out[key] = item
			}
		}
		return out
	case []any:
		if depth >= 4 {
			return nil
		}
		sample := make([]any, 0, 4)
		for _, i := range []int{len(v) - 1, 0, len(v) - 2, 1} {
			if i >= 0 && i < len(v) && (len(v) >= 4 || len(sample) < len(v)) {
				sample = append(sample, appExcerpt(v[i], depth+1))
			}
		}
		return struct {
			Count  int   `json:"count"`
			Sample []any `json:"sample"`
		}{len(v), sample}
	case string:
		if strings.HasPrefix(strings.TrimSpace(v), "data:") {
			return nil
		}
		return data.BoundContext(v, 160)
	default:
		return value
	}
}

func AppContent(state []byte) string {
	var stateObject map[string]any
	decoder := json.NewDecoder(bytes.NewReader(state))
	decoder.UseNumber()
	if len(state) > 128<<10 || !json.Valid(state) || decoder.Decode(&stateObject) != nil || len(stateObject) == 0 {
		return ""
	}
	raw, err := json.Marshal(appExcerpt(stateObject, 0))
	if err != nil {
		return ""
	}
	return data.BoundContext(string(raw), 2048)
}

func AddApp(p *data.Packet, s data.App, remaining *int) {
	s.Title = data.BoundContext(s.Title, 240)
	s.Description = data.BoundContext(s.Description, 480)
	raw, err := json.Marshal(s)
	size := len(raw) + 1 // separator, or the opening bracket
	if len(p.Apps) == 0 {
		size++ // closing bracket
	}
	if err != nil || size > *remaining || len(p.Apps) >= data.AppLimit {
		return
	}
	*remaining -= size
	p.Apps = append(p.Apps, s)
}
