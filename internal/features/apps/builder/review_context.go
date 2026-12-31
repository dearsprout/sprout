package builder

import (
	"context"
	"io"
	"strings"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"golang.org/x/net/html"
)

// Match unchanged unique lines in order. Unmatched spans are always retained.
func reviewDiff(base, src dynamicdata.Source) []change {
	out := []change{}
	for _, d := range sourceDiff(base, src) {
		if len(d.Before)+len(d.After) < 4096 {
			out = append(out, d)
			continue
		}
		a, b := strings.SplitAfter(d.Before, "\n"), strings.SplitAfter(d.After, "\n")
		positions := map[string]int{}
		for j, line := range b {
			if _, found := positions[line]; found {
				positions[line] = -1
			} else {
				positions[line] = j
			}
		}
		start, end := 0, 0
		emit := func(i, j int) {
			old, next := strings.Join(a[start:i], ""), strings.Join(b[end:j], "")
			if old != next {
				col := 1
				if start == 0 {
					col = d.Column
				}
				out = append(out, change{d.File, d.Line + start, col, old, next})
			}
			start, end = i+1, j+1
		}
		for i, line := range a {
			if j, ok := positions[line]; ok && j >= end {
				emit(i, j)
			}
		}
		emit(len(a), len(b))
	}
	return out
}

// Compare raw markup, skipping only text inside style elements.
func outsideStyles(page string) (string, bool) {
	z := html.NewTokenizer(strings.NewReader(page))
	var out strings.Builder
	style := false
	for {
		t := z.Next()
		if t == html.ErrorToken {
			return out.String(), z.Err() == io.EOF && !style
		}
		if style && t == html.TextToken {
			continue
		}
		out.Write(z.Raw())
		if t == html.StartTagToken || t == html.EndTagToken {
			name, _ := z.TagName()
			style = t == html.StartTagToken && strings.EqualFold(string(name), "style")
		}
	}
}

func excerpts(src dynamicdata.Source, diff []change) []string {
	lines := map[string][]string{"index.html": strings.Split(src.HTML, "\n"), "server.js": strings.Split(src.Program, "\n")}
	var result []string
	offset := map[string]int{}
	for _, d := range diff {
		file := lines[d.File]
		i := d.Line - 1 + offset[d.File]
		n := strings.Count(d.After, "\n")
		offset[d.File] += n - strings.Count(d.Before, "\n")
		if i < 0 || i > len(file) {
			return nil
		}
		result = append(result, strings.Join(file[max(0, i-4):min(len(file), i+n+5)], "\n"))
	}
	return result
}

// Only the initiating chat can supply evidence. Exclude attachments, tools,
// assistant paraphrases and turns accepted after the delegation.
func (x *run) userIntent(ctx context.Context, term string) []string {
	parent, err := x.Store.WorkByID(ctx, x.Work.SessionID, x.Work.DelegationRecipientID)
	if err != nil || !parent.InteractiveChat() || parent.SessionID != x.Work.SessionID {
		return nil
	}
	history, err := x.Store.HistoryForWork(ctx, parent, 80)
	if err != nil {
		return nil
	}
	var matches []string
	add := func(text string) {
		if len(matches) < 5 && len(text) <= 2048 && strings.Contains(strings.ToLower(text), strings.ToLower(term)) {
			matches = append(matches, text)
		}
	}
	add(parent.Text)
	for i := len(history) - 1; i >= 0 && len(matches) < 5; i-- {
		if history[i].Role == "user" {
			add(history[i].Text)
		}
	}
	return matches
}

func (r request) runReview(ctx context.Context) (string, error) {
	// At most one intent lookup and one source expansion. Invalid output
	// retains the single format retry used by one-shot observers.
	r.task.Input = append([]agent.Item(nil), r.task.Input...)
	for attempt := 0; ; attempt++ {
		text, err := r.observe(ctx, r.task)
		if err != nil || ctx.Err() != nil || r.id == visualID || r.decision(text).Status != appsdata.ReviewIncomplete || attempt >= 2 {
			return text, err
		}
		answer := strings.TrimSpace(text)
		if term, ok := strings.CutPrefix(answer, "NEED_INTENT "); ok && r.lookup != nil {
			term = strings.TrimSpace(term)
			if term != "" && len(term) <= 96 && !strings.ContainsAny(term, "\r\n") {
				evidence := agent.Text("user", encode(map[string]any{"user_matches_newest_first": r.lookup(ctx, term)})).WithQuoted(true)
				r.task.Input = append(r.task.Input, evidence)
				r.lookup = nil
				continue
			}
		}
		if attempt > 0 && (answer != "NEED_SOURCE" || r.full == "") {
			return text, nil
		}
		if r.full != "" {
			r.task.Input[0] = agent.Text("user", r.full).WithImages(r.task.Input[0].Images).WithQuoted(true)
			r.full = ""
		}
	}
}
