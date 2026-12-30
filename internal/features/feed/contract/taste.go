package contract

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"
	"unicode"
)

const TasteProjectionVersion = 3

// TasteObservation is an input to the taste editor only. It is intentionally
// distinct from Plan, which goes to the reporting and commissioning seats.
type TasteObservation struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	PostID   string    `json:"postId,omitempty"`
	Title    string    `json:"title,omitempty"`
	Category string    `json:"category,omitempty"`
	Text     string    `json:"words,omitempty"`
	Verdict  string    `json:"verdict,omitempty"`
	At       time.Time `json:"at"`
}

type TasteInput struct {
	Brief        string             `json:"brief"`
	Revision     int64              `json:"-"`
	Observations []TasteObservation `json:"observations"`
}

func (input TasteInput) Digest() [sha256.Size]byte {
	data, _ := json.Marshal(input)
	return sha256.Sum256(data)
}

type TasteNote struct {
	Subject     string   `json:"subject"`
	Angle       string   `json:"angle"`
	Stance      string   `json:"stance"`
	Scope       string   `json:"scope"`
	Strength    string   `json:"strength,omitempty"`
	EvidenceIDs []string `json:"evidenceIds,omitempty"`
}

// TastePost is host-only. Reads never enter the editor input or its cache key.
type TastePost struct {
	PostID   string
	Coverage Coverage
	SeenAt   *time.Time
	Engaged  bool
}

type TasteSnapshot struct {
	Posts  []TastePost
	Input  TasteInput
	Result []TasteNote
	Cached bool
}

func (input TasteInput) ValidatedNotes(proposed []TasteNote) []TasteNote {
	notes := []TasteNote{}
	byID := make(map[string]TasteObservation, len(input.Observations))
	for _, observed := range input.Observations {
		byID[observed.ID] = observed
	}
	seen := map[string]bool{}
	for _, note := range proposed {
		if len(notes) == 12 {
			break
		}
		note.Strength = "" // Only the host computes this for the current edition.
		note.Subject = strings.Join(strings.Fields(note.Subject), " ")
		note.Angle = strings.Join(strings.Fields(note.Angle), " ")
		key := strings.ToLower(note.Subject + "\x00" + note.Angle)
		if seen[key] || !tasteLabel(note.Subject, 80) || !tasteLabel(note.Angle, 100) ||
			note.Stance != "more" && note.Stance != "less" || note.Scope != "subject" && note.Scope != "category" ||
			len(note.EvidenceIDs) == 0 || len(note.EvidenceIDs) > 8 || excludedTasteSubject(input.Brief, note.Subject) {
			continue
		}
		if !note.supported(byID) || input.quotesConversation(note) {
			continue
		}
		seen[key] = true
		notes = append(notes, note)
	}
	return notes
}

func (note TasteNote) supported(available map[string]TasteObservation) bool {
	distinct := map[string]bool{}
	seen := map[string]bool{}
	for _, id := range note.EvidenceIDs {
		observation, ok := available[id]
		if !ok || seen[id] || observation.Kind == "assistant" {
			return false
		}
		seen[id] = true
		switch observation.Verdict {
		case "like", "love", "shared":
			if note.Stance != "more" {
				return false
			}
		case "dislike":
			if note.Stance != "less" {
				return false
			}
		}
		if observation.PostID != "" {
			distinct[observation.PostID] = true
		}
	}
	return note.Scope == "subject" || len(distinct) >= 3
}

func (input TasteInput) quotesConversation(note TasteNote) bool {
	for _, observation := range input.Observations {
		if observation.Text == "" {
			continue
		}
		raw := tasteComparable(observation.Text)
		// Public topic names naturally occur verbatim in user requests. Keep
		// the label/privacy checks above; never turn taste labels into queries.
		// The angle must remain an editorial paraphrase, not transcript text.
		text := tasteComparable(note.Angle)
		if text != "" && strings.Contains(raw, text) {
			return true
		}
	}
	return false
}

func tasteComparable(value string) string {
	return strings.ToLower(strings.Join(strings.FieldsFunc(value, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), ""))
}

func tasteLabel(value string, max int) bool {
	return ValidText(value, max) && !PrivateTerm.MatchString(value) && !longNumber.MatchString(value) &&
		!longToken.MatchString(value) && !strings.ContainsAny(value, "@:/\\`<>{}\"")
}

func excludedTasteSubject(brief, subject string) bool {
	for _, line := range TopicProseLines(brief) {
		for _, clause := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("，。！？；,!?;", r) }) {
			if ExcludedNatural.MatchString(clause) && strings.Contains(strings.ToLower(clause), strings.ToLower(subject)) {
				return true
			}
		}
	}
	return false
}
