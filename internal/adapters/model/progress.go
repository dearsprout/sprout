package model

import (
	"context"
	"io"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// Observe body bytes even for partial frames, keepalives and JSON replies.
// Only parsed deltas add characters. Never pass a provider-supplied name
// through to an observer, including partial or undeclared function names.
type progressReader struct {
	io.Reader
	report func(llm.StreamProgress)
	names  map[string]string
}

func meter(ctx context.Context, body io.Reader, tools []llm.Tool) io.Reader {
	report := llm.Progress(ctx)
	if report == nil {
		return body
	}
	r := &progressReader{body, report, make(map[string]string, len(tools))}
	for _, t := range tools {
		if wire, err := toolWireName(t.Name); err == nil {
			r.names[wire] = t.Name
		}
	}
	return r
}
func (r *progressReader) Read(buf []byte) (int, error) {
	n, err := r.Reader.Read(buf)
	if n > 0 {
		r.report(llm.StreamProgress{})
	}
	return n, err
}
func (r *progressReader) text(thinking, output string) {
	if r == nil {
		return
	}
	if thinking != "" {
		r.report(llm.StreamProgress{ThinkingChars: utf8.RuneCountInString(thinking)})
	}
	if output != "" {
		r.report(llm.StreamProgress{OutputChars: utf8.RuneCountInString(output)})
	}
}
func (r *progressReader) arguments(name, delta string) {
	if r == nil {
		return
	}
	r.report(llm.StreamProgress{Arguments: true, Tool: r.names[name], OutputChars: utf8.RuneCountInString(delta)})
}
