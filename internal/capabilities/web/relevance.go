package web

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Publishers receive no query. Latin words must match at token boundaries.
// Chinese function words and generic suffixes separate topic phrases.
type terms map[string]bool

var hanSeparators = regexp.MustCompile(`中的|对于|关于|以及|最新|近期|应用|进展|方法|研究|优化|机制|技术|在|的|与|和`)
var wordPattern = regexp.MustCompile(`[\pL\pN\pM]+(?:[-.]\d+)*`)

func searchTerms(text string) terms {
	text = keywords(text)
	out := terms{}
	// Keep numeric suffixes together (GPT-6.3, Hy4.1) and short model
	// numbers (iPhone 17). Apply the same date removal to result text.
	words := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Han, r) {
			return ' '
		}
		return unicode.ToLower(r)
	}, text)
	for _, word := range wordPattern.FindAllString(words, -1) {
		switch word {
		case "also", "before", "between", "could", "did", "does", "had", "more", "most", "other", "should", "than", "then", "there", "those", "through", "would",
			"about", "after", "and", "are", "been", "but", "can", "for", "from", "has", "have",
			"how", "into", "its", "not", "our", "that", "the", "their", "these", "this", "what",
			"when", "where", "which", "who", "why", "will", "with", "was", "were", "you", "your",
			"latest", "recent", "developments", "advances", "applications", "methods", "progress", "updates", "news":
			continue
		}
		if utf8.RuneCountInString(word) >= 3 || word == "ai" || word == "ml" || len(word) == 2 && strings.Trim(word, "0123456789") == "" {
			out[word] = true
		}
	}
	for _, run := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) {
		for _, phrase := range hanSeparators.Split(run, -1) {
			if utf8.RuneCountInString(phrase) >= 2 {
				out[phrase] = true
			}
		}
	}
	return out
}

// A title can name the subject without repeating the writer's entire angle.
// For long uninterrupted phrases require four consecutive characters, never
// a single isolated bigram. Two disjoint fragments can also corroborate
// a phrase when wording differs between the title and summary.
func phraseScore(phrase string, h Result) float64 {
	chars := []rune(phrase)
	if strings.Contains(h.Title, phrase) || strings.Contains(h.Snippet, phrase) {
		return 1
	}
	if len(chars) > 4 {
		for i := 0; i+4 <= len(chars); i++ {
			if strings.Contains(h.Title, string(chars[i:i+4])) {
				return 0.75
			}
		}
	}
	// Also allow the title and summary to corroborate complementary
	// parts of a compound, with at most one omitted leading modifier.
	for i := 3; i <= len(chars)-2; i++ {
		left, right := string(chars[1:i]), string(chars[i:])
		if strings.Contains(h.Title, left) && strings.Contains(h.Snippet, right) {
			return 0.5
		}
	}
	return 0
}

func (query terms) coverage(h Result) float64 {
	if len(query) == 0 {
		return 0
	}
	doc := searchTerms(h.Title + " " + h.Snippet)
	score := 0.0
	strong := false
	matches := 0
	for term := range query {
		r, _ := utf8.DecodeRuneInString(term)
		if unicode.Is(unicode.Han, r) {
			hit := phraseScore(term, h)
			if hit == 0 {
				continue
			}
			score += hit
			if utf8.RuneCountInString(term) >= 3 && (hit < 1 || strings.Contains(h.Title, term)) {
				strong = true
			}
		} else if doc[term] {
			score++
		} else {
			continue
		}
		matches++
	}
	if !strong && (matches < min(2, len(query)) || 2*matches < len(query)) {
		return 0
	}
	return score / float64(len(query))
}

// SubjectCoverage measures a proposed topic against an existing subject.
// It confers no authority to turn the proposed text into a search query.
func SubjectCoverage(subject, title, detail string) float64 {
	return searchTerms(subject).coverage(Result{Title: title, Snippet: detail})
}
