package contract

import (
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const ResearchVersion = 3

// PublicTopics is a host-owned vocabulary. No model or private packet can add
// words to a public search query. Selection may legitimately be empty.
func PublicTopics() map[string]string {
	return map[string]string{
		"science":    "science and scientific discoveries",
		"technology": "technology and engineering",
		"culture":    "arts and culture",
		"books":      "books and literature",
		"design":     "design and architecture",
		"history":    "history and archaeology",
		"nature":     "nature and the environment",
		"food":       "food and cooking",
		"travel":     "travel and outdoor recreation",
		"holidays":   "public holidays and seasonal celebrations",
		"home":       "home gardening and everyday living",
		"sports":     "sports and exercise",
	}
}

func PublicQuery(topic string) string {
	subject, ok := PublicTopics()[topic]
	if !ok {
		return ""
	}
	return subject + " latest developments"
}

// PublicURL is a citation filter, not a downloader or a claim of source truth.
func PublicURL(raw string) string {
	if len(raw) > 2048 || strings.ContainsAny(raw, "\\ \r\n\t") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	name := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	last, _ := utf8.DecodeLastRuneInString(name)
	if _, err := netip.ParseAddr(name); err == nil || !strings.Contains(name, ".") || !unicode.IsLetter(last) {
		return ""
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home.arpa"} {
		if strings.HasSuffix(name, suffix) {
			return ""
		}
	}
	return u.String()
}

type PublicSource struct {
	Page          *publicweb.Page `json:"page,omitempty"`
	ID            string          `json:"id"`
	TopicID       string          `json:"topicId"`
	QueryVersion  int             `json:"queryVersion"`
	QueryDigest   string          `json:"queryDigest"`
	URL           string          `json:"url"`
	Notes         string          `json:"notes"`
	RetrievedAt   time.Time       `json:"retrievedAt"`
	ExpiresAt     time.Time       `json:"expiresAt"`
	ContentDigest string          `json:"contentDigest"`
}

func (s PublicSource) ComputeContentDigest() string {
	return Digest(struct {
		URL, Notes string
		Page       *publicweb.Page
	}{s.URL, s.Notes, s.Page})
}

func (s PublicSource) Valid(at time.Time) bool {
	if PublicQuery(s.TopicID) == "" || s.QueryVersion != ResearchVersion || s.QueryDigest != Digest(PublicQuery(s.TopicID)) || PublicURL(s.URL) == "" || !Text(s.Notes, 7200) || s.RetrievedAt.IsZero() || s.RetrievedAt.After(at) || !s.ExpiresAt.After(at) || s.ExpiresAt.After(s.RetrievedAt.Add(24*time.Hour)) || s.ContentDigest != s.ComputeContentDigest() {
		return false
	}
	if s.Page == nil || !s.Page.Valid() || s.Page.FinalURL != s.URL || s.Page.RetrievedAt.After(s.RetrievedAt) {
		return false
	}
	id := s.ID
	s.ID = ""
	return id == "public:"+Digest(s)
}

type ResearchTopic struct {
	ID          string         `json:"id"`
	QueryDigest string         `json:"queryDigest"`
	Status      string         `json:"status"`           // pending, success, empty, failed, unavailable
	Reason      string         `json:"reason,omitempty"` // bounded host category, never provider error body
	FinishedAt  time.Time      `json:"finishedAt,omitempty"`
	Sources     []PublicSource `json:"sources,omitempty"`
}

type Research struct {
	Version int             `json:"version"`
	Topics  []ResearchTopic `json:"topics"`
}

func (r *Research) Valid() bool {
	if r == nil {
		return true
	} // Search is an optional provider capability.
	if r.Version != ResearchVersion || len(r.Topics) > 3 {
		return false
	}
	seen := map[string]bool{}
	for _, t := range r.Topics {
		if seen[t.ID] || PublicQuery(t.ID) == "" || t.QueryDigest != Digest(PublicQuery(t.ID)) || len(t.Sources) > 3 {
			return false
		}
		seen[t.ID] = true
		switch t.Status {
		case "pending":
			if !t.FinishedAt.IsZero() || len(t.Sources) > 0 {
				return false
			}
		case "success":
			if len(t.Sources) == 0 {
				return false
			}
			ids := map[string]bool{}
			for _, s := range t.Sources {
				if s.QueryVersion != ResearchVersion || s.TopicID != t.ID || !s.RetrievedAt.Equal(t.FinishedAt) || !s.Valid(t.FinishedAt) || ids[s.ID] {
					return false
				}
				ids[s.ID] = true
			}
		case "empty", "failed", "unavailable":
			if t.FinishedAt.IsZero() || len(t.Sources) > 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (r *Research) Sources(ids []string, at time.Time) ([]PublicSource, error) {
	if !r.Valid() || len(ids) > 9 {
		return nil, recorderr.ErrInvalid
	}
	result := []PublicSource{}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || r == nil {
			return nil, recorderr.ErrInvalid
		}
		seen[id] = true
		found := false
		for _, t := range r.Topics {
			if t.Status != "success" {
				continue
			}
			for _, s := range t.Sources {
				if s.ID == id && s.Valid(at) {
					result = append(result, s)
					found = true
				}
			}
		}
		if !found {
			return nil, recorderr.ErrInvalid
		}
	}
	return result, nil
}

func SourcesCurrent(sources []PublicSource, at time.Time) bool {
	if len(sources) > 9 {
		return false
	}
	seen := map[string]bool{}
	for _, s := range sources {
		if seen[s.ID] || !s.Valid(at) {
			return false
		}
		seen[s.ID] = true
	}
	return true
}

// Check every proposed public reference; public evidence never replaces the
// private message/memory ownership checks in Packet.Validate.
func (p Packet) SourcesCurrent(v Proposal, at time.Time) bool {
	if !p.Research.Valid() {
		return false
	}
	for _, o := range v.Opportunities {
		sources, err := p.Research.Sources(o.EvidenceSourceIDs, at)
		if err != nil {
			return false
		}
		for _, s := range sources {
			if o.ExpiresAt.After(s.ExpiresAt) {
				return false
			}
		}
	}
	for _, i := range v.Ideas {
		if _, err := p.Research.Sources(i.EvidenceSourceIDs, at); err != nil {
			return false
		}
	}
	return true
}

func (s PublicSource) Matches(page publicweb.Page) bool {
	return s.Page != nil && page.Valid() && page.URL == s.Page.URL && s.Page.FinalURL == s.URL &&
		(page.FinalURL == s.URL || cookieRedirect(*s.Page) && cookieRedirect(page)) &&
		page.Title == s.Page.Title && Digest(page.Publication) == Digest(s.Page.Publication) &&
		slices.EqualFunc(evidenceParagraphs(page), evidenceParagraphs(*s.Page), func(a, b publicweb.Paragraph) bool {
			return a.Text == b.Text
		})
}

// Nature redirects anonymous readers back to the exact article or listing
// with a fresh cookie error ID. Never strip a parameter from the requested
// address, another redirect target, the stored receipt or the citation.
var cookieErrorQuery = regexp.MustCompile(`^error=cookies_not_supported&code=[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func cookieRedirect(p publicweb.Page) bool {
	target, query, ok := strings.Cut(p.FinalURL, "?")
	return ok && target == p.URL && strings.HasPrefix(target, "https://www.nature.com/") &&
		len(p.Redirects) > 0 && p.Redirects[len(p.Redirects)-1] == p.FinalURL && cookieErrorQuery.MatchString(query)
}

// Each paragraph contributes at least one line. Keep the entire summary
// window and all subsequent body text, ignoring only trailing navigation
// outside that window. Region tags alone describe layout, not text.
func evidenceParagraphs(p publicweb.Page) []publicweb.Paragraph {
	parts := p.Paragraphs
	for len(parts) > web.WindowLines && parts[len(parts)-1].Region == publicweb.Boilerplate {
		parts = parts[:len(parts)-1]
	}
	return parts
}
