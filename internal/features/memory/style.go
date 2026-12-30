package memory

import (
	"strings"
	"unicode"

	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

// Locate the section after applying line edits. Grouping the two kinds of
// additions keeps ordinary notes outside a section created in the same batch.
func addUserLines(markdown string, ordinary, styles []string) string {
	start, _, end := identitydata.StyleSection(markdown)
	if start < 0 {
		if len(styles) > 0 {
			ordinary = append(ordinary, identitydata.StyleHeading)
			ordinary = append(ordinary, styles...)
		}
		return insertLines(markdown, len(markdown), ordinary)
	}
	if end == len(markdown) {
		markdown = insertLines(markdown, start, ordinary)
		end = len(markdown)
	} else {
		markdown = insertLines(markdown, len(markdown), ordinary)
	}
	// Leave the blank lines separating sections in place.
	if len(styles) > 0 {
		last := len(strings.TrimRightFunc(markdown[:end], unicode.IsSpace))
		if newline := strings.IndexByte(markdown[last:end], '\n'); newline >= 0 {
			end = last + newline + 1
		}
		markdown = insertLines(markdown, end, styles)
	}
	return markdown
}

func insertLines(markdown string, at int, lines []string) string {
	if len(lines) == 0 {
		return markdown
	}
	before := markdown[:at]
	if before != "" && !strings.HasSuffix(before, "\n") {
		before += "\n"
	}
	return before + strings.Join(lines, "\n") + "\n" + markdown[at:]
}
