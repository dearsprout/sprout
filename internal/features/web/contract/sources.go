package contract

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

var sourceURLPattern = regexp.MustCompile(`https?://[^\s<>"` + "`" + `\\]+`)

func SourceURLs(text string) []string {
	var urls []string
	// Decode JSON first so escaped URLs are compared exactly, without allowing
	// substring matches, query changes or a different opaque identifier.
	var value any
	if json.Unmarshal([]byte(text), &value) == nil {
		var walk func(any)
		walk = func(v any) {
			switch v := v.(type) {
			case string:
				if u, err := url.Parse(v); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && !strings.ContainsAny(v, " \n\t\r") {
					urls = append(urls, v)
				} else {
					urls = append(urls, SourceURLs(v)...)
				}
			case []any:
				for _, item := range v {
					walk(item)
				}
			case map[string]any:
				for _, item := range v {
					walk(item)
				}
			}
		}
		// JSON strings would recursively decode to themselves only if they still
		// contain enclosing quotes; decoding removes those on each pass.
		walk(value)
		return urls
	}
	for _, raw := range sourceURLPattern.FindAllString(text, -1) {
		raw = strings.TrimRight(raw, ".,;!?]}，。；！？）】’'")
		for strings.HasSuffix(raw, ")") && strings.Count(raw, ")") > strings.Count(raw, "(") {
			raw = strings.TrimSuffix(raw, ")")
		}
		if u, err := url.Parse(raw); err == nil && u.Host != "" && u.User == nil {
			urls = append(urls, raw)
		}
	}
	return urls
}
