package editorial

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

type dateHint struct {
	URL       string  `json:"url"`
	Published *string `json:"published_at"`
	Days      *int    `json:"age_days"`
	Old       bool    `json:"outside_window"`
}
type reuse struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}
type sourceAudit struct {
	Unit            int        `json:"post_index"`
	Band            string     `json:"time_sensitivity"`
	Fabricated      []string   `json:"unobserved,omitempty"`
	Unused          []string   `json:"unused,omitempty"`
	Dates           []dateHint `json:"dates"`
	Reused          []reuse    `json:"reused,omitempty"`
	Missing         []string   `json:"missing_sources,omitempty"`
	Unlinked        []string   `json:"not_linked,omitempty"`
	PrimaryMismatch bool       `json:"primary_mismatch,omitempty"`
}

func addDistinct(list *[]string, v string) {
	if !slices.Contains(*list, v) {
		*list = append(*list, v)
	}
}
func sourceTime(v string) (time.Time, bool) {
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
func audit(units []FeedUnit, m material, report json.RawMessage, p feeddata.Plan) []sourceAudit {
	available := slices.Clone(m.Opened)
	var file struct {
		Findings []FeedFinding `json:"findings"`
	}
	_ = json.Unmarshal(report, &file)
	for _, f := range file.Findings {
		for _, s := range f.Sources {
			if m.has(s.URL) {
				addDistinct(&available, s.URL)
			}
		}
	}
	var out []sourceAudit
	day, _ := time.Parse(time.DateOnly, p.Edition.ReadingDay)
	for i, u := range units {
		a := sourceAudit{Unit: i, Band: u.TimeSensitivity}
		var links, sources []string
		scanLinks(u.Body, func(url string) bool { addDistinct(&links, url); return true })
		dates := map[string]*string{}
		for _, s := range u.Sources {
			addDistinct(&sources, s.URL)
			dates[s.URL] = s.PublishedAt
			if !slices.Contains(links, s.URL) {
				addDistinct(&a.Unlinked, s.URL)
			}
		}
		a.PrimaryMismatch = len(links) > 0 && (len(sources) == 0 || links[0] != sources[0])
		for _, url := range links {
			if !slices.Contains(sources, url) {
				addDistinct(&a.Missing, url)
				addDistinct(&sources, url)
			}
		}
		for _, url := range available {
			if !slices.Contains(sources, url) {
				addDistinct(&a.Unused, url)
			}
		}
		for _, url := range sources {
			if !m.has(url) {
				addDistinct(&a.Fabricated, url)
			}
			hint := dateHint{URL: url, Published: dates[url]}
			if hint.Published != nil {
				if t, ok := sourceTime(*hint.Published); ok {
					date, _ := time.Parse(time.DateOnly, t.Format(time.DateOnly))
					n := int(day.Sub(date).Hours() / 24)
					hint.Days = &n
					hint.Old = n > web.SensitivityDays(u.TimeSensitivity)
				}
			}
			a.Dates = append(a.Dates, hint)
			for _, prev := range p.Coverage {
				if prev.SourceURL == url || slices.ContainsFunc(prev.Sources, func(s feeddata.Source) bool { return s.URL == url }) {
					a.Reused = append(a.Reused, reuse{url, prev.Title, prev.Summary})
				}
			}
		}
		out = append(out, a)
	}
	return out
}
func (m material) has(url string) bool {
	return feeddata.ValidSourceURL(url) && slices.Contains(m.URLs, url)
}

var inline = regexp.MustCompile(`!?\[([^\]\n]*)\]\(\s*<?([^\s<>()]+(?:\([^()\s]*\)[^\s<>()]*)*)>?(?:\s+"[^"]*")?\s*\)`)
var bare = regexp.MustCompile(`(?i)https?://[^\s<>"'\[\]，。！？；、（）]+|\bu[0-9a-f]{24}\b`)

// Preserve the label when removing an unobserved destination. Scan text
// between links separately so punctuation cannot authorize a URL prefix.
func scanLinks(text string, keep func(string) bool) string {
	plain := func(s string) string {
		return bare.ReplaceAllStringFunc(s, func(match string) string {
			u := strings.TrimRight(match, ".,;!?*")
			for strings.HasSuffix(u, ")") && strings.Count(u, ")") > strings.Count(u, "(") {
				u = strings.TrimSuffix(u, ")")
			}
			if keep(u) {
				return match
			}
			return match[len(u):]
		})
	}
	var out strings.Builder
	offset := 0
	for _, idx := range inline.FindAllStringSubmatchIndex(text, -1) {
		out.WriteString(plain(text[offset:idx[0]]))
		if keep(text[idx[4]:idx[5]]) {
			out.WriteString(text[idx[0]:idx[1]])
		} else {
			out.WriteString(plain(text[idx[2]:idx[3]]))
		}
		offset = idx[1]
	}
	out.WriteString(plain(text[offset:]))
	return out.String()
}

func (u FeedUnit) publish(m material, at time.Time) (feeddata.Draft, bool, error) {
	stripped := false
	allowed := func(url string) bool {
		if !m.has(url) {
			stripped = true
			return false
		}
		return true
	}
	d := feeddata.Draft{Icon: u.Icon, Title: scanLinks(u.Title, allowed), Body: scanLinks(u.Body, allowed), Why: scanLinks(u.Why, allowed), Category: scanLinks(u.Category, allowed), Editorial: feeddata.Editorial{Kicker: scanLinks(u.Kicker, allowed)}}
	for _, src := range u.Sources {
		if !allowed(src.URL) {
			continue
		}
		source := feeddata.Source{URL: src.URL, Title: scanLinks(src.Title, allowed), VerifiedAt: at.UTC()}
		if src.PublishedAt != nil {
			source.Published = *src.PublishedAt
		}
		if len(d.Sources) == 0 {
			d.SourceURL = src.URL
		}
		d.Sources = append(d.Sources, source)
	}
	if u.ActBy != nil {
		if t, ok := sourceTime(*u.ActBy); ok {
			d.Actionable = true
			d.ActBy = &t
		}
	}
	normalized, err := feed.ParseDraft(FeedEncode(d))
	return normalized, stripped, err
}

type seenCoverage struct{ titles, bodies map[string]bool }

func titleKey(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
func newCoverage(prior []feeddata.Coverage) seenCoverage {
	s := seenCoverage{map[string]bool{}, map[string]bool{}}
	for _, p := range prior {
		s.titles[titleKey(p.Title)] = true
		s.bodies[p.SourceURL+"\n"+titleKey(p.Body)] = true
	}
	return s
}
func (s seenCoverage) duplicate(d feeddata.Draft) bool {
	k, b := titleKey(d.Title), d.SourceURL+"\n"+titleKey(d.Body)
	if s.titles[k] || s.bodies[b] {
		return true
	}
	s.titles[k], s.bodies[b] = true, true
	return false
}
