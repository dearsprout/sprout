package web

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"golang.org/x/net/publicsuffix"
)

const maxPerDomain = 2

func (h Result) RegistrableDomain() string {
	u, err := url.Parse(h.URL)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	domain, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return host
	}
	return domain
}

// Move excess hits behind the page in rank order. Source caches keep all
// candidates and only the vertical time filter contributes to Dropped.
func rankDomains(hits []Result, limit int) int {
	counts := make(map[string]int)
	var later []Result
	n := 0
	for _, h := range hits {
		if n == limit {
			break
		}
		domain := h.RegistrableDomain()
		if domain != "" && counts[domain] >= maxPerDomain {
			later = append(later, h)
			continue
		}
		counts[domain]++
		hits[n] = h
		n++
	}
	copy(hits[n:], later)
	return n
}

func Canonical(raw string) string {
	if !publicweb.AllowedURL(raw) {
		return ""
	}
	u, _ := url.Parse(raw)
	u.Host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	u.Fragment = ""
	u.RawFragment = ""
	u.ForceQuery = false
	if u.Path == "" {
		u.Path = "/"
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for k := range values {
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "utm_") || lower == "fbclid" || lower == "gclid" || lower == "msclkid" {
			values.Del(k)
		}
	}
	u.RawQuery = values.Encode()
	return u.String()
}

func bounded(v string, n int) string {
	v = strings.TrimSpace(strings.ToValidUTF8(v, ""))
	if len(v) <= n {
		return v
	}
	v = v[:n]
	for !utf8.ValidString(v) {
		v = v[:len(v)-1]
	}
	return v
}
func date(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02", "2006-01-02 15:04:05", time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, "Mon, 2 Jan 2006 15:04:05 -0700", "20060102T150405Z"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t
		}
	}
	return time.Time{}
}
func normalize(raw []Result, d SourceDef, q Query) []Result {
	hits := []Result{}
	seen := map[string]int{}
	var query terms
	if d.Engine == "rss" {
		query = searchTerms(q.Query)
	}
	var sites [][]string
	if d.Engine == "rss" || keywordEngine(d.Engine) {
		sites = siteOperator.FindAllStringSubmatch(q.Query, -1)
	}
	for _, h := range raw {
		h.URL = Canonical(h.URL)
		if h.URL == "" || !matchesSites(h.URL, sites) {
			continue
		}
		t := date(h.PublishedAt)
		h.PublishedAt = ""
		if !t.IsZero() {
			h.PublishedAt = t.UTC().Format(time.RFC3339)
		}
		// A crawler's first observation may bound discovery time, but can
		// never establish an article's actual date of publication.
		indexed := date(h.IndexedAt)
		h.IndexedAt = ""
		if !indexed.IsZero() {
			h.IndexedAt = indexed.UTC().Format(time.RFC3339)
			if t.IsZero() {
				t = indexed
			}
		}
		if (!q.Since.IsZero() || !q.Until.IsZero()) && (t.IsZero() || t.Before(q.Since) || !q.Until.IsZero() && t.After(q.Until)) {
			continue
		}
		h.Title = bounded(h.Title, 256)
		h.Snippet = bounded(h.Snippet, 1800)
		h.Relevance = 0
		if query != nil {
			h.Relevance = query.coverage(h)
			if h.Relevance == 0 {
				continue
			}
		}
		h.URLID = SourceID(h.URL)
		h.Source = d.ID
		if i, ok := seen[h.URL]; ok {
			if h.Relevance > hits[i].Relevance {
				hits[i] = h
			}
			continue
		}
		seen[h.URL] = len(hits)
		hits = append(hits, h)
	}
	if query != nil {
		slices.SortStableFunc(hits, func(a, b Result) int { return cmp.Compare(b.Relevance, a.Relevance) })
	}
	// Larger pages and date windows can promote a later hit. For small
	// unwindowed queries only the top source ranks participate in RRF.
	if q.Limit <= maxPerDomain && q.TimeSensitivity == "" && !q.NewsVertical() {
		return hits[:min(q.Limit, len(hits))]
	}
	return hits
}
func merge(q Query, sources []Source, groups [][]Result, now time.Time) []Result {
	// Repository search can match terms buried in a README while its
	// title and description have no bearing on the news query. Apply the
	// same subject check to cached and fresh results before exposing leads.
	var subject terms
	if q.PreferNews {
		subject = searchTerms(q.Query)
	}
	scores := map[string]float64{}
	positions := map[string]int{}
	hits := []Result{}
	for i, group := range groups {
		for j, h := range group {
			def := sources[i].Def
			if def.Engine == "github" && len(subject) > 0 && subject.coverage(h) == 0 {
				continue
			}
			weight := def.Weight
			if q.PreferNews || q.NewsVertical() {
				if def.Engine == "wikipedia" || def.Engine == "github" {
					weight *= 0.15
				}
			}
			if q.PreferNews || q.NewsVertical() || !q.Since.IsZero() || !q.Until.IsZero() {
				weight *= freshness(h, q, now)
			}
			if sources[i].Def.Engine == "rss" {
				weight *= h.Relevance
				if weight == 0 {
					continue
				}
			}
			if _, ok := scores[h.URL]; !ok {
				// The per-source score belongs to the cache, not the fused result.
				h.Relevance = 0
				positions[h.URL] = len(hits)
				hits = append(hits, h)
			} else if n := positions[h.URL]; hits[n].PublishedAt == "" && h.PublishedAt != "" {
				hits[n].PublishedAt = h.PublishedAt
			}
			scores[h.URL] += weight / float64(61+j)
		}
	}
	slices.SortStableFunc(hits, func(a, b Result) int { return cmp.Compare(scores[b.URL], scores[a.URL]) })
	return hits
}

// Recency is a soft preference inside the requested window. IndexedAt is
// useful for discovery but does not establish an article's publication date.
func freshness(hit Result, q Query, now time.Time) float64 {
	if !q.Until.IsZero() && q.Until.Before(now) {
		now = q.Until
	}
	at := date(hit.PublishedAt)
	if at.IsZero() {
		at = date(hit.IndexedAt)
	}
	if at.IsZero() {
		return 0.5
	}
	halfLife := 7 * 24 * time.Hour
	if !q.Since.IsZero() && q.Since.Before(now) {
		halfLife = now.Sub(q.Since) / 2
	}
	return 0.25 + 0.75/(1+float64(max(0, now.Sub(at)))/float64(max(time.Hour, halfLife)))
}
