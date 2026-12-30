package web

import (
	"encoding/json"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// Observe accepts host input and explicitly typed receipt fields. Neither
// assistant text, page prose nor arbitrary successful tools establish URLs.
func Observe(messages []runagent.Item, users bool) webcap.Observations {
	var observed webcap.Observations
	type key struct {
		id    string
		round int
	}
	calls := map[key]string{}
	for _, m := range messages {
		if m.Role == "user" {
			observed.URLs = append(observed.URLs, m.SourceURLs...)
			if users {
				observed.URLs = append(observed.URLs, webdata.SourceURLs(m.Text())...)
			}
		}
		if m.Role == "assistant" {
			for _, c := range m.Calls() {
				calls[key{c.ID, c.Step}] = c.Name
			}
		}
		if m.Role != "tool" || m.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		k := key{m.CallID(), m.ToolRound}
		switch calls[k] {
		case "browser.search":
			var r webcap.Response
			if json.Unmarshal([]byte(m.Text()), &r) == nil {
				for _, h := range r.Results {
					if publicweb.AllowedURL(h.URL) {
						observed.URLs = append(observed.URLs, h.URL)
					}
				}
			}
		case "browser.open":
			var v webcap.View
			if json.Unmarshal([]byte(m.Text()), &v) == nil && v.Status == "success" && publicweb.AllowedURL(v.URL) {
				observed.Opened = append(observed.Opened, v)
				observed.URLs = append(observed.URLs, v.URL)
				if publicweb.AllowedURL(v.FinalURL) && v.FinalURL != v.URL {
					observed.URLs = append(observed.URLs, v.FinalURL)
				}
				for _, link := range v.Links {
					if publicweb.AllowedURL(link.URL) {
						observed.URLs = append(observed.URLs, link.URL)
					}
				}
			}
		}
		delete(calls, k)
	}
	return observed
}

func ObservedURLs(messages []runagent.Item, users bool) []string {
	return Observe(messages, users).URLs
}
