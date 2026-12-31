package ideas

import (
	"fmt"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var categoryName = regexp.MustCompile(`^\p{Han}{2,6}$`)

var proposalKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,79}$`)

var contextVersion = regexp.MustCompile(`^[a-f0-9]{64}$`)

func validText(value string, max int, multiline bool) bool {
	return strings.TrimSpace(value) != "" && len(value) <= max && utf8.ValidString(value) &&
		!strings.ContainsFunc(value, func(r rune) bool {
			return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t' || r == '\r'))
		})
}

// ValidateProposals checks the entire batch before any card is persisted.
// Evidence ownership and meaning are checked by the preparing service.
func ValidateProposals(proposals []ideasdata.Proposal) error {
	if len(proposals) > 3 {
		return fmt.Errorf("%w: at most three idea proposals", recorderr.ErrInvalid)
	}
	keys := map[string]bool{}
	for _, p := range proposals {
		if !proposalKey.MatchString(p.Key) || keys[p.Key] || p.Detail.ID != "" {
			return fmt.Errorf("%w: idea key must be unique and card ID must be server assigned", recorderr.ErrInvalid)
		}
		keys[p.Key] = true
		if !categoryName.MatchString(p.Detail.Category) {
			return fmt.Errorf("%w: idea category requires 2 to 6 Chinese characters", recorderr.ErrInvalid)
		}
		if err := validateProposalContent(p.Detail, p.Sections, p.Build); err != nil {
			return err
		}
		if (p.SceneDate == "" && len(p.EvidenceMessageIDs) == 0 && p.EvidenceContext == nil && len(p.EvidenceConnectorIDs) == 0) || len(p.EvidenceMessageIDs) > 12 || len(p.EvidenceConnectorIDs) > 4 {
			return fmt.Errorf("%w: idea needs message or memory evidence", recorderr.ErrInvalid)
		}
		if e := p.EvidenceContext; e != nil && (e.SceneDate != "" || !contextVersion.MatchString(e.Version) || !validText(e.Quote, 2048, true)) {
			return fmt.Errorf("%w: invalid idea memory evidence", recorderr.ErrInvalid)
		}
		seen := map[string]bool{}
		for _, id := range p.EvidenceMessageIDs {
			if !chatdata.ValidMessageID(id) || seen[id] {
				return fmt.Errorf("%w: invalid idea evidence", recorderr.ErrInvalid)
			}
			seen[id] = true
		}
	}
	return nil
}

func validatePreparedDetail(d ideasdata.Detail, sections map[string]string) error {
	if d.Kind != chatdata.SessionApp || !validText(d.Title, 240, false) || !validText(d.Summary.Summary, 1200, false) ||
		!validText(d.Preview.Title, 240, false) || !validText(d.Preview.Description, 1600, false) ||
		len(d.Items) < 1 || len(d.Items) > 6 || len(sections) != len(d.Items) {
		return fmt.Errorf("%w: invalid prepared idea detail", recorderr.ErrInvalid)
	}
	seen := map[string]bool{}
	total := 0
	for _, item := range d.Items {
		body, exists := sections[item.ID]
		if !proposalKey.MatchString(item.ID) || seen[item.ID] || !item.Selectable || !validText(item.Title, 240, false) ||
			!validText(item.Summary, 1200, false) || !exists || !validText(body, 24000, true) {
			return fmt.Errorf("%w: idea items need unique IDs and prepared content", recorderr.ErrInvalid)
		}
		seen[item.ID] = true
		total += len(body)
	}
	if total > 64000 {
		return fmt.Errorf("%w: prepared idea content is too large", recorderr.ErrInvalid)
	}
	return nil
}

// BuildPrepared only assembles the sections already shown in the stored card.
// It makes no external calls and cannot turn a preview into an unprepared task.
func BuildPrepared(detail ideasdata.Detail, sections map[string]string, input ideasdata.ExecuteInput) (ideasdata.Plan, error) {
	if err := validatePreparedDetail(detail, sections); err != nil {
		return ideasdata.Plan{}, err
	}
	input, err := input.Normalize()
	if err != nil {
		return ideasdata.Plan{}, err
	}
	var body strings.Builder
	summary := selectedSummary(detail, input)
	body.WriteString("# " + detail.Title + "\n\n" + summary.Summary + "\n")
	selected := []string{}
	count := 0
	for _, item := range detail.Items {
		if input.Mode != ideasdata.Full && !slices.Contains(input.ItemIDs, item.ID) {
			continue
		}
		count++
		selected = append(selected, item.ID)
		body.WriteString("\n## " + item.Title + "\n\n" + sections[item.ID] + "\n")
	}
	if count == 0 || (input.Mode == ideasdata.SelectedItems && count != len(input.ItemIDs)) {
		return ideasdata.Plan{}, fmt.Errorf("%w: item is unavailable for this idea", recorderr.ErrInvalid)
	}
	return ideasdata.Plan{Idea: summary, SelectedItemIDs: selected, FilePath: "灵感成果.md", FileBody: body.String()}, nil
}

func selectedSummary(detail ideasdata.Detail, input ideasdata.ExecuteInput) ideasdata.Summary {
	result := detail.Summary
	if input.Mode == ideasdata.SelectedItems {
		parts := []string{}
		for _, item := range detail.Items {
			if item.Selectable && slices.Contains(input.ItemIDs, item.ID) {
				parts = append(parts, item.Title+"："+item.Summary)
			}
		}
		result.Summary = strings.Join(parts, "；")
	}
	return result
}
