package publicweb

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type publicationMetadata struct {
	value    *publicweb.Publication
	conflict bool
}

func (m *publicationMetadata) add(raw, source string) {
	if m.conflict {
		return
	}
	value := strings.TrimSpace(raw)
	if len(value) > 96 {
		return
	}
	if d, err := time.Parse("2006/1/2", value); err == nil {
		value = d.Format(time.DateOnly)
	} else if !publicweb.ValidDate(value) {
		return
	}
	if old := m.value; old != nil {
		if old.Value == value {
			return
		}
		// A date-only citation and a timestamp for the same day corroborate
		// each other. Keep the more precise assertion, reject real conflicts.
		if len(value) == len(time.DateOnly) && strings.HasPrefix(old.Value, value+"T") {
			return
		}
		if len(old.Value) != len(time.DateOnly) || !strings.HasPrefix(value, old.Value+"T") {
			a, ea := time.Parse(time.RFC3339, old.Value)
			b, eb := time.Parse(time.RFC3339, value)
			if ea == nil && eb == nil && a.Equal(b) {
				return
			}
			m.value = nil
			m.conflict = true
			return
		}
	}
	m.value = &publicweb.Publication{Value: value, Evidence: source + "=" + strings.TrimSpace(raw)}
}

func (m *publicationMetadata) meta(content string, keys ...string) {
	for _, k := range keys {
		switch k {
		case "pubdate", "article:published_time", "datepublished", "citation_date", "citation_publication_date", "dc.date", "dc.date.issued", "dcterms.issued":
			m.add(content, "meta "+k+" content")
			return
		}
	}
}

// Only traverse document entities. Dates of embedded authors, comments,
// illustrations and recommended articles do not date the page.
func (m *publicationMetadata) jsonLD(v any) {
	switch node := v.(type) {
	case []any:
		for _, item := range node {
			m.jsonLD(item)
		}
	case map[string]any:
		if date, ok := node["datePublished"].(string); ok {
			m.add(date, "json-ld datePublished")
		}
		m.jsonLD(node["@graph"])
		m.jsonLD(node["mainEntity"])
	}
}

var pathDate = regexp.MustCompile(`^t([12][0-9]{3})([0-9]{2})([0-9]{2})(?:[_.-]|$)|^([12][0-9]{3})([0-9]{2})([0-9]{2})$`)
var splitDate = regexp.MustCompile(`^([12][0-9]{3})/([0-9]{2})/([0-9]{2})/`)

func publicationDate(meta publicationMetadata, lines []publicweb.Paragraph, heading int, title, address string) (*publicweb.Publication, bool) {
	if meta.value != nil || meta.conflict {
		return meta.value, meta.conflict
	}
	if header, conflict := publicweb.HeaderPublication(lines, heading, title); header != nil || conflict {
		return header, conflict
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, false
	}
	var path publicationMetadata
	for rest := strings.TrimPrefix(u.EscapedPath(), "/"); rest != ""; {
		part, tail, slash := strings.Cut(rest, "/")
		if m := splitDate.FindStringSubmatch(rest); m != nil {
			path.add(strings.Join(m[1:], "/"), "url path /"+m[0])
		}
		if m := pathDate.FindStringSubmatch(part); m != nil {
			if m[1] != "" {
				path.add(strings.Join(m[1:4], "/"), "url path /"+m[0])
			} else if slash {
				path.add(strings.Join(m[4:], "/"), "url path /"+m[0]+"/")
			}
		}
		rest = tail
	}
	return path.value, path.conflict
}
