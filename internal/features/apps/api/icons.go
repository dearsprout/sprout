// Package api resolves display choices for unassigned apps.
package api

import (
	"bytes"
	"strings"

	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
	"golang.org/x/net/html"
)

const defaultIcon = "file_folder"

// MatchIcon is used once for an unassigned app. Prefer the specific subject
// over generic words such as "计划" and "记录". Never inspect live business state.
func MatchIcon(title, text, page string) string {
	fallback, specific := icons.MatchFields(title, text)
	if specific {
		return fallback
	}
	if page != "" {
		name, specific := icons.Match(pageText(page))
		if specific || fallback == "" && name != "" {
			return name
		}
	}
	if fallback != "" {
		return fallback
	}
	return defaultIcon
}

func pageText(page string) string {
	z := html.NewTokenizer(strings.NewReader(page))
	var out bytes.Buffer
	for out.Len() < 4096 {
		switch z.Next() {
		case html.ErrorToken:
			return out.String()
		case html.StartTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style", "noscript":
				z.Next()
			}
		case html.TextToken:
			out.Write(z.Text())
			out.WriteByte(' ')
		}
	}
	return out.String()
}
