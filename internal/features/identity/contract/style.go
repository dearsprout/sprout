package contract

import (
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const StyleHeading = "## 风格偏好"

// StylePreferences returns only the body of the first style section in USER.md.
func StylePreferences(markdown string) string {
	_, body, end := StyleSection(markdown)
	return VisiblePersonaText(markdown[body:end])
}

// Use top-level Markdown headings so examples in code blocks, comments and
// block quotes cannot open a section. Offsets refer to the unmodified file.
func StyleSection(markdown string) (start, body, end int) {
	start, body, end = -1, len(markdown), len(markdown)
	source := []byte(markdown)
	doc := goldmark.DefaultParser().Parse(text.NewReader(source))
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		h, ok := node.(*ast.Heading)
		if !ok || h.Level > 2 {
			continue
		}
		pos := strings.LastIndexByte(markdown[:h.Pos()], '\n') + 1
		if start >= 0 {
			end = pos
			break
		}
		line, _, newline := strings.Cut(markdown[pos:], "\n")
		if h.Level == 2 && strings.TrimSpace(line) == StyleHeading {
			start = pos
			if newline {
				body = pos + len(line) + 1
			}
		}
	}
	return start, body, end
}
