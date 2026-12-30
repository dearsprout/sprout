package feed

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

func tasteKey(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

// Use the most specific literal taste subject across changing category names.
// Without a match, retain the public assignment topic or the post's own label.
func CoverageTopic(c feeddata.Coverage, notes []feeddata.TasteNote) string {
	fields := []string{c.Topic, c.Category, c.Title}
	var subject string
	longest := 0
	for _, note := range notes {
		key := tasteKey(note.Subject)
		length := utf8.RuneCountInString(key)
		if length > longest && slices.ContainsFunc(fields, func(v string) bool {
			return strings.Contains(tasteKey(v), key)
		}) {
			subject, longest = note.Subject, length
		}
	}
	if subject != "" {
		return subject
	}
	for _, v := range fields {
		if label := strings.Join(strings.Fields(v), " "); label != "" {
			return label
		}
	}
	return ""
}

// A subject may have several angles. Count each observation once per subject,
// including other explicit reactions and shares on the same evidenced post.
// A discussion only has a sign when the editor cited that exact observation.
func tasteScore(subject string, snapshot feeddata.TasteSnapshot, at time.Time) (float64, map[string]bool) {
	signs := make(map[string]int)
	for _, note := range snapshot.Result {
		if tasteKey(note.Subject) != subject {
			continue
		}
		sign := 1
		if note.Stance == "less" {
			sign = -1
		}
		for _, id := range note.EvidenceIDs {
			if prior, ok := signs[id]; ok && prior != sign {
				signs[id] = 0
			} else {
				signs[id] = sign
			}
		}
	}
	linked := make(map[string]bool)
	for _, o := range snapshot.Input.Observations {
		if _, ok := signs[o.ID]; ok && o.PostID != "" {
			linked[o.PostID] = true
		}
	}
	decay := func(when time.Time) float64 {
		return math.Exp2(-max(0, at.Sub(when).Hours()) / (30 * 24))
	}
	var score float64
	for _, o := range snapshot.Input.Observations {
		if !linked[o.PostID] {
			continue
		}
		var weight float64
		switch o.Kind {
		case "reaction":
			switch o.Verdict {
			case "like":
				weight = 1
			case "love":
				weight = 2
			case "dislike":
				weight = -2
			}
		case "share":
			weight = 1.5
		case "discussion":
			weight = float64(signs[o.ID])
		}
		score += weight * decay(o.At)
	}

	// Newest first. A single read is neutral, and an unread or engaged
	// post ends the streak. The penalty can never outweigh a fresh like.
	streak := 0
	for _, post := range snapshot.Posts {
		if !linked[post.PostID] && tasteKey(CoverageTopic(post.Coverage, snapshot.Result)) != subject {
			continue
		}
		if post.Engaged || linked[post.PostID] || post.SeenAt == nil {
			break
		}
		streak++
		if streak > 1 {
			score -= 0.15 * decay(*post.SeenAt)
		}
		if streak == 6 {
			break
		}
	}
	return score, linked
}

func tasteStrength(score float64) string {
	switch {
	case score >= 4:
		return "strong"
	case score >= 1.75:
		return "medium"
	default:
		return "weak"
	}
}

// PrepareTaste freezes the current weights, never the evidence, in the plan.
// Reading the same cached notes a month later still halves the signal.
func PrepareTaste(plan *feeddata.Plan, snapshot feeddata.TasteSnapshot) {
	at := time.Now()
	if plan.Edition != nil {
		at = plan.Edition.At
	}
	scores := make(map[string]float64)
	notes := slices.Clone(snapshot.Result)
	for i := range notes {
		n := &notes[i]
		key := tasteKey(n.Subject)
		if _, ok := scores[key]; !ok {
			score, linked := tasteScore(key, snapshot, at)
			scores[key] = score
			// Evidence can name the subject even when the headline does not.
			for _, post := range snapshot.Posts {
				if !linked[post.PostID] {
					continue
				}
				for j := range plan.Coverage {
					c := &plan.Coverage[j]
					if c.Title == post.Coverage.Title && c.PublishedAt.Equal(post.Coverage.PublishedAt) {
						c.Topic = n.Subject
					}
				}
			}
		}
		n.Strength = tasteStrength(scores[key])
		n.EvidenceIDs = nil
	}
	slices.SortStableFunc(notes, func(a, b feeddata.TasteNote) int {
		return cmp.Compare(scores[tasteKey(b.Subject)], scores[tasteKey(a.Subject)])
	})
	plan.TasteNotes = notes
}

func PublishedWithinDay(edition *feeddata.Edition, at time.Time) bool {
	return edition != nil && !at.IsZero() && !at.After(edition.At) && edition.At.Sub(at) <= feeddata.PulseHistoryWindow
}
