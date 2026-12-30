package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// Decode each row independently. Even a field with the wrong JSON type must
// not discard unrelated edits. Keep original indexes through sorting.
type memoryProposal struct {
	Facts   []json.RawMessage `json:"facts"`
	Changes []json.RawMessage `json:"changes"`
	Forget  []int64           `json:"forget,omitempty"`
}

type memoryFact struct {
	Source int64  `json:"source"`
	Text   string `json:"text"`
}

type memoryChange struct {
	index   int
	section string

	File       string          `json:"file"`
	RawSection json.RawMessage `json:"section,omitempty"`
	Line       *int            `json:"line"`
	Before     *string         `json:"before"`
	After      *string         `json:"after"`
	Source     int64           `json:"source"`
}

// Diagnostics contain host-defined field names and rules only. In particular
// an unknown JSON key, a decoder error or a before/after value can be private.
type proposalIssue struct {
	field, rule string
}

func (e *proposalIssue) Error() string {
	return fmt.Sprintf("%s: %s: %s", ErrMemoryProposal, e.field, e.rule)
}
func (e *proposalIssue) Unwrap() error { return ErrMemoryProposal }

func decodeObject(raw []byte, dst any) *proposalIssue {
	if len(raw) == 0 || raw[0] != '{' {
		return &proposalIssue{"object", "expected_object"}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		var mismatch *json.UnmarshalTypeError
		if errors.As(err, &mismatch) {
			return &proposalIssue{mismatch.Field, "wrong_json_type"}
		}
		return &proposalIssue{"object", "unknown_field"}
	}
	return nil
}

func parseProposal(raw string) (memoryProposal, *proposalIssue) {
	var p memoryProposal
	if len(raw) > 64<<10 {
		return p, &proposalIssue{"response", "exceeds_65536_bytes"}
	}
	if !utf8.ValidString(raw) {
		return p, &proposalIssue{"response", "invalid_utf8"}
	}
	raw = strings.TrimSpace(raw)
	if body, ok := strings.CutPrefix(raw, "```json\n"); ok && strings.HasSuffix(body, "```") {
		raw = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	data := []byte(raw)
	if !json.Valid(data) {
		return p, &proposalIssue{"response", "expected_single_json_value"}
	}
	if issue := decodeObject(data, &p); issue != nil {
		return p, issue
	}
	switch {
	case p.Facts == nil:
		return p, &proposalIssue{"facts", "required_array"}
	case p.Changes == nil:
		return p, &proposalIssue{"changes", "required_array"}
	case len(p.Forget) > 256:
		return p, &proposalIssue{"forget", "exceeds_message_window"}
	case len(p.Facts)+len(p.Changes) > 128:
		return p, &proposalIssue{"facts+changes", "exceeds_128_entries"}
	}
	return p, nil
}

func validateLine(field, line string) *proposalIssue {
	switch {
	case len(line) > 2048:
		return &proposalIssue{field, "exceeds_2048_bytes"}
	case strings.ContainsAny(line, "\x00\r\n"):
		return &proposalIssue{field, "must_be_single_line_without_nul"}
	case strings.TrimSpace(line) == "":
		return &proposalIssue{field, "blank"}
	}
	return nil
}

func rejectProposal(r *memorydata.MemoryResult, ctx context.Context, array string, index int, raw json.RawMessage, issue *proposalIssue) {
	r.Rejected++
	log := telemetry.Logger(ctx)
	if array == "changes" {
		var target struct {
			File string
			Line *int
		}
		if json.Unmarshal(raw, &target) == nil && (target.File == "MEMORY.md" || target.File == "USER.md") {
			log = log.With("file", target.File)
			if target.Line != nil {
				log = log.With("line", *target.Line)
			}
		}
	}
	log.WarnContext(ctx, "memory proposal entry rejected",
		"entry", fmt.Sprintf("%s[%d]", array, index), "field", issue.field, "rule", issue.rule, "entry_bytes", len(raw))
}

func (c *memoryChange) validate(mode string, files map[string][]string, sources map[int64]time.Time) *proposalIssue {
	if c.RawSection != nil && json.Unmarshal(c.RawSection, &c.section) != nil {
		return &proposalIssue{"section", "wrong_json_type"}
	}
	lines, knownFile := files[c.File]
	_, knownSource := sources[c.Source]
	switch {
	case !knownSource:
		return &proposalIssue{"source", "unknown_message"}
	case !knownFile:
		return &proposalIssue{"file", "expected_MEMORY.md_or_USER.md"}
	case c.Line == nil:
		return &proposalIssue{"line", "required_integer"}
	case *c.Line < 0 || *c.Line > len(lines):
		return &proposalIssue{"line", "out_of_range"}
	case c.After == nil:
		return &proposalIssue{"after", "required_string"}
	case c.Before == nil:
		return &proposalIssue{"before", "required_string"}
	case *c.Line == 0 && mode != Nightly:
		return &proposalIssue{"line", "addition_only_at_night"}
	case *c.Line == 0 && *c.Before != "":
		return &proposalIssue{"before", "addition_requires_empty_string"}
	case *c.Line > 0 && c.section != "":
		return &proposalIssue{"section", "only_for_additions"}
	case c.File == "USER.md" && c.RawSection != nil && c.section != identitydata.StyleHeading:
		return &proposalIssue{"section", "expected_style_preferences_heading"}
	case *c.Line > 0 && strings.TrimSpace(*c.Before) == "":
		return &proposalIssue{"before", "blank"}
	case *c.Line > 0 && *c.Before != lines[*c.Line-1]:
		return &proposalIssue{"before", "original_line_mismatch"}
	}
	if *c.Line == 0 || *c.After != "" {
		return validateLine("after", *c.After)
	}
	return nil
}

// Validate the resulting file, rolling back only the candidate that broke a
// budget or document invariant. The original line coordinates never move.
func (f *memoryFile) apply(c memoryChange, existing []string, forget bool) (bool, *proposalIssue) {
	line, after := *c.Line, *c.After
	if line == 0 {
		addition := memoryAddition{text: after, section: c.section}
		if c.File == "MEMORY.md" {
			at, issue := f.sectionEnd(c.section)
			if issue != nil {
				return false, issue
			}
			addition.at = at
		}
		if slices.Contains(existing, after) {
			return false, nil
		}
		prior := f.additions
		f.additions = append(prior, addition)
		if _, issue := f.render(); issue != nil {
			f.additions = prior
			return false, issue
		}
	} else {
		if _, used := f.edits[line]; used {
			return false, &proposalIssue{"line", "duplicate_edit"}
		}
		if *c.Before == after {
			return false, nil
		}
		f.edits[line] = memoryEdit{after: after, forget: forget}
		if _, issue := f.render(); issue != nil {
			delete(f.edits, line)
			return false, issue
		}
	}
	return true, nil
}
