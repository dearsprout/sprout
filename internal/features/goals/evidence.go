package goals

import (
	"sort"
	"strings"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
)

func bounded(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}

func text(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && !strings.ContainsRune(value, 0) && strings.TrimSpace(value) != ""
}

type span struct {
	seq        int64
	start, end int
}

func (s span) overlaps(other span) bool {
	return s.seq == other.seq && s.start < other.end && other.start < s.end
}

// Only unambiguous, exact substrings of the user's own visible statement count.
func locate(messages []data.Statement, c data.Citation) (span, bool) {
	if !text(c.Quote, 2048) {
		return span{}, false
	}
	for _, m := range messages {
		if m.ID != c.MessageID || m.Role != "user" {
			continue
		}
		start := strings.Index(m.Text, c.Quote)
		if start < 0 || strings.LastIndex(m.Text, c.Quote) != start {
			return span{}, false
		}
		return span{m.Seq, start, start + len(c.Quote)}, true
	}
	return span{}, false
}

func allocate(messages []data.Statement, quotes []data.Citation) ([]span, bool) {
	if len(quotes) == 0 || len(quotes) > 8 {
		return nil, false
	}
	var out []span
	for _, quote := range quotes {
		s, ok := locate(messages, quote)
		if !ok {
			return nil, false
		}
		for _, other := range out {
			if s.overlaps(other) {
				return nil, false
			}
		}
		out = append(out, s)
	}
	return out, true
}

func validatedActivities(l data.Ledger, group responsibility, activities []data.Activity) ([]data.Activity, bool) {
	if len(activities) == 0 || len(activities) > 8 {
		return nil, false
	}
	var used []span
	var result []data.Activity
	earliest := map[string]span{}
	for _, a := range activities {
		spans, ok := allocate(l.Messages, a.Evidence)
		if !ok || !text(a.Body, 4096) {
			return nil, false
		}
		duplicate := false
		for _, entry := range group.record.Recent {
			if strings.TrimSpace(entry.Body) == strings.TrimSpace(a.Body) {
				duplicate = true
			}
		}
		for _, s := range spans {
			assigned := false
			for _, owner := range group.spans {
				if s.seq == owner.seq && s.start >= owner.start && s.end <= owner.end {
					assigned = true
				}
			}
			if !assigned {
				return nil, false
			}
			for _, u := range used {
				if u.overlaps(s) {
					return nil, false
				}
			}
			used = append(used, s)
			for _, old := range l.Claims {
				if claim, ok := locate(l.Messages, old); ok && s.overlaps(claim) {
					duplicate = true
				}
			}
		}
		if duplicate {
			continue
		}
		if _, ok := earliest[a.Body]; ok {
			continue
		}
		first := spans[0]
		for _, s := range spans[1:] {
			if earlier(s, first) {
				first = s
			}
		}
		earliest[a.Body] = first
		result = append(result, a)
	}
	sort.SliceStable(result, func(i, j int) bool { return earlier(earliest[result[i].Body], earliest[result[j].Body]) })
	return result, len(result) > 0
}
func earlier(a, b span) bool { return a.seq < b.seq || a.seq == b.seq && a.start < b.start }
