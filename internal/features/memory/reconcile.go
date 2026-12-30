package memory

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const (
	Review  = memorydata.Review
	Nightly = memorydata.Nightly
)

var ErrMemoryProposal = memorydata.ErrMemoryProposal

type memoryEdit struct {
	after  string
	forget bool
}

type memoryAddition struct {
	text, section string
	at            int // Original insertion line for MEMORY.md.
}

type memoryFile struct {
	validate  func(persona.PersonaDocumentID, string) error
	doc       persona.PersonaDocument
	lines     []string
	budget    int
	edits     map[int]memoryEdit
	additions []memoryAddition
}

// MEMORY.md additions can only name an existing section in the original file.
func (f memoryFile) sectionEnd(section string) (int, *proposalIssue) {
	if section == "" {
		return len(f.lines), nil
	}
	if !strings.HasPrefix(section, "## ") {
		return 0, &proposalIssue{"section", "expected_memory_level_two_heading"}
	}
	start := slices.IndexFunc(f.lines, func(line string) bool { return strings.TrimRight(line, "\r\n") == section })
	if start < 0 {
		return 0, &proposalIssue{"section", "heading_not_found"}
	}
	end := start + 1
	for end < len(f.lines) && !strings.HasPrefix(f.lines[end], "## ") && !strings.HasPrefix(f.lines[end], "# ") {
		end++
	}
	for end > start+1 && strings.TrimSpace(f.lines[end-1]) == "" {
		end--
	}
	return end, nil
}

func (f memoryFile) render() (string, *proposalIssue) {
	if len(f.edits) == 0 && len(f.additions) == 0 {
		return f.doc.Markdown, nil
	}
	insert := map[int][]string{}
	var ordinary, styles []string
	for _, a := range f.additions {
		switch {
		case f.doc.ID == persona.MemoryDocument:
			insert[a.at] = append(insert[a.at], a.text)
		case a.section == identitydata.StyleHeading:
			styles = append(styles, a.text)
		default:
			ordinary = append(ordinary, a.text)
		}
	}
	var b strings.Builder
	for i := 0; i <= len(f.lines); i++ {
		if additions := insert[i]; len(additions) > 0 {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(strings.Join(additions, "\n") + "\n")
		}
		if i == len(f.lines) {
			break
		}
		line := f.lines[i]
		if replacement, ok := f.edits[i+1]; ok {
			if replacement.after == "" {
				continue
			}
			b.WriteString(replacement.after)
			b.WriteString(line[len(strings.TrimRight(line, "\r\n")):])
		} else {
			b.WriteString(line)
		}
	}
	next := b.String()
	if len(ordinary)+len(styles) > 0 {
		next = addUserLines(next, ordinary, styles)
	}
	if len(next) > f.budget && len(next) >= len(f.doc.Markdown) {
		return "", &proposalIssue{"after", fmt.Sprintf("document_exceeds_%d_bytes_without_shrinking", f.budget)}
	}
	if strings.TrimSpace(next) == "" && strings.TrimSpace(f.doc.Markdown) != "" {
		// A document can consist entirely of personal facts, without a
		// heading. Only explicit, source-bound erasures may remove the last
		// content. Ordinary cleanup still cannot wipe a document.
		for _, edit := range f.edits {
			if !edit.forget {
				return "", &proposalIssue{"after", "would_empty_document"}
			}
		}
	}
	if f.validate(f.doc.ID, next) != nil {
		return "", &proposalIssue{"after", "invalid_document"}
	}
	return next, nil
}

func (d *Files) memoryFiles() ([]memoryFile, error) {
	docs, err := d.persona.ReadPersonaBatch(persona.MemoryDocument, persona.UserDocument)
	if err != nil {
		return nil, err
	}
	files := []memoryFile{{budget: 8192}, {budget: 4096}}
	for i, doc := range docs {
		f := &files[i]
		f.doc = doc
		f.validate = d.persona.ValidatePersonaDocument
		f.edits = map[int]memoryEdit{}
		for line := range strings.SplitAfterSeq(doc.Markdown, "\n") {
			if line != "" {
				f.lines = append(f.lines, line)
			}
		}
	}
	return files, nil
}

// Maintain performs one quoted, tool-free observation outside the file lock.
// The caller rechecks transcript visibility after inference, before returning.
func (d *Files) Maintain(ctx context.Context, mode string, day time.Time, messages []memorydata.MemoryMessage, observe func(context.Context, string) (string, error)) (memorydata.MemoryResult, error) {
	var result memorydata.MemoryResult
	if mode != Review && mode != Nightly || len(messages) == 0 {
		return result, ErrMemoryProposal
	}
	files, err := d.memoryFiles()
	if err != nil {
		return result, err
	}
	numbered := map[string][]string{}
	for _, f := range files {
		numbered[f.doc.Filename] = []string{}
		for _, line := range f.lines {
			numbered[f.doc.Filename] = append(numbered[f.doc.Filename], strings.TrimRight(line, "\r\n"))
		}
	}
	sources := map[int64]time.Time{}
	local := slices.Clone(messages)
	for i, m := range local {
		// A successful review already identified this source. Do not send its
		// private text back for extraction, even after a service restart.
		if m.DeleteOnly {
			local[i].Text = ""
		}
		local[i].At = m.At.In(day.Location())
		sources[m.Seq] = local[i].At
	}
	input, err := json.Marshal(map[string]any{"mode": mode, "date": day.Format(time.DateOnly), "timezone": day.Location().String(), "messages": local, "files": numbered})
	if err != nil {
		return result, err
	}
	raw, err := observe(ctx, string(input))
	if err != nil {
		return result, err
	}
	ctx = telemetry.With(ctx, "mode", mode, "day", day.Format(time.DateOnly))
	plan, issue := parseProposal(raw)
	if issue != nil {
		telemetry.Logger(ctx).WarnContext(ctx, "memory proposal rejected", "field", issue.field, "rule", issue.rule, "response_bytes", len(raw))
		return result, issue
	}
	result, journal := plan.reconcile(ctx, mode, messages, sources, files, numbered)
	if result.Facts == 0 && result.Changes == 0 {
		return result, nil
	}
	return result, d.commitMemory(ctx, files, day, journal)
}

func (plan memoryProposal) reconcile(ctx context.Context, mode string, messages []memorydata.MemoryMessage, sources map[int64]time.Time, files []memoryFile, numbered map[string][]string) (memorydata.MemoryResult, string) {
	var result memorydata.MemoryResult
	// Group each user message and its replies, independently per session even
	// when the nightly window interleaves several conversations.
	turns, last := map[int64]int64{}, map[string]int64{}
	for _, msg := range messages {
		if msg.Role == "user" || last[msg.Session] == 0 {
			last[msg.Session] = msg.Seq
		}
		turns[msg.Seq] = last[msg.Session]
	}
	deleteOnly := map[int64]bool{}
	for _, msg := range messages {
		if msg.DeleteOnly {
			deleteOnly[turns[msg.Seq]] = true
		}
	}
	for i, seq := range plan.Forget {
		if turn, ok := turns[seq]; ok {
			deleteOnly[turn] = true
		} else {
			rejectProposal(&result, ctx, "forget", i, nil, &proposalIssue{"source", "unknown_message"})
		}
	}
	var changes []memoryChange
	for i, row := range plan.Changes {
		change := memoryChange{index: i}
		issue := decodeObject(row, &change)
		if issue == nil {
			issue = change.validate(mode, numbered, sources)
		}
		if issue != nil {
			rejectProposal(&result, ctx, "changes", i, row, issue)
			continue
		}
		changes = append(changes, change)
	}
	// Remove first so a later deletion wins over an earlier rewrite and frees
	// space before additions. Source order is stable within each group.
	slices.SortStableFunc(changes, func(a, b memoryChange) int {
		if (*a.After == "") != (*b.After == "") {
			return cmp.Compare(*a.After, *b.After)
		}
		return cmp.Compare(a.Source, b.Source)
	})
	var displaced strings.Builder
	for _, change := range changes {
		turn := turns[change.Source]
		line, before, after := *change.Line, *change.Before, *change.After
		if after != "" && deleteOnly[turn] {
			rejectProposal(&result, ctx, "changes", change.index, plan.Changes[change.index], &proposalIssue{"after", "delete_only_source"})
			continue
		}
		f := &files[slices.IndexFunc(files, func(f memoryFile) bool { return f.doc.Filename == change.File })]
		applied, issue := f.apply(change, numbered[change.File], slices.Contains(plan.Forget, change.Source))
		if issue != nil {
			rejectProposal(&result, ctx, "changes", change.index, plan.Changes[change.index], issue)
			continue
		}
		if !applied {
			continue
		}
		if after == "" {
			deleteOnly[turn] = true
		} else if line == 0 {
			numbered[change.File] = append(numbered[change.File], after)
		} else {
			fmt.Fprintf(&displaced, "- %s [#%d] 已替换的旧记录（%s 第 %d 行） %s\n", sources[change.Source].Format(time.RFC3339), change.Source, change.File, line, before)
		}
		result.Changes++
	}
	for _, msg := range messages {
		if deleteOnly[turns[msg.Seq]] {
			result.DeleteOnly = append(result.DeleteOnly, msg.Seq)
		}
	}
	var facts []memoryFact
	for i, row := range plan.Facts {
		var fact memoryFact
		issue := decodeObject(row, &fact)
		if issue == nil {
			switch turn, ok := turns[fact.Source]; {
			case mode != Nightly:
				issue = &proposalIssue{"facts", "nightly_only"}
			case !ok:
				issue = &proposalIssue{"source", "unknown_message"}
			case deleteOnly[turn]:
				issue = &proposalIssue{"source", "delete_only_source"}
			default:
				issue = validateLine("text", fact.Text)
			}
		}
		if issue != nil {
			rejectProposal(&result, ctx, "facts", i, row, issue)
			continue
		}
		facts = append(facts, fact)
	}
	slices.SortStableFunc(facts, func(a, b memoryFact) int { return cmp.Compare(a.Source, b.Source) })
	var journal strings.Builder
	for _, fact := range facts {
		fmt.Fprintf(&journal, "- %s [#%d] %s\n", sources[fact.Source].Format(time.RFC3339), fact.Source, fact.Text)
	}
	result.Facts = len(facts)
	journal.WriteString(displaced.String())
	return result, journal.String()
}

func (d *Files) commitMemory(ctx context.Context, files []memoryFile, day time.Time, journal string) error {
	originals := make([]persona.PersonaDocument, len(files))
	for i, f := range files {
		originals[i] = f.doc
	}
	return d.persona.CommitPersonaBatch(ctx, originals, func(i int) (string, error) {
		rendered, issue := files[i].render()
		if issue != nil {
			return "", issue
		}
		return rendered, nil
	}, func() error {
		if journal == "" {
			return nil
		}
		dir, err := d.journalDir(true)
		if err != nil {
			return err
		}
		defer dir.Close()
		_, err = journalFile(dir, day.Format(time.DateOnly)+".md", journal)
		return err
	})
}
