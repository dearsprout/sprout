package contract

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	titleLimit   = 40
	summaryLimit = 120
	lineBreaks   = "\r\n\v\f\u0085\u2028\u2029"
)

// DeriveTitle takes a short label from the first line of the task body.
func DeriveTitle(text string) string {
	line := strings.TrimSpace(text)
	if i := strings.IndexAny(line, lineBreaks); i >= 0 {
		line = line[:i]
	}
	if i := strings.IndexAny(line, "。！？.!?…"); i > 0 {
		line = line[:i]
	}
	runes := []rune(line)
	if len(runes) == 0 {
		return "定时任务"
	}
	return strings.TrimSpace(string(runes[:min(len(runes), titleLimit)]))
}

func (t *Task) NormalizeDisplay() error {
	t.Title, t.Summary = strings.TrimSpace(t.Title), strings.TrimSpace(t.Summary)
	if t.Title == "" {
		return errors.New("title must not be empty")
	}
	for _, field := range []struct {
		name, value string
		limit       int
	}{{"title", t.Title, titleLimit}, {"summary", t.Summary, summaryLimit}} {
		if strings.ContainsAny(field.value, lineBreaks+"\x00") {
			return fmt.Errorf("%s must be a single line without NUL", field.name)
		}
		if n := utf8.RuneCountInString(field.value); n > field.limit {
			return fmt.Errorf("shorten %s to at most %d characters (received %d)", field.name, field.limit, n)
		}
	}
	return nil
}
