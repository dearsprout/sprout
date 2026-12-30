package publicweb

import (
	"regexp"
	"strings"
	"time"
)

const calendarDay = `([12][0-9]{3})[-/年]([0-9]{1,2})[-/月]([0-9]{1,2})日?`

var (
	headerDate = regexp.MustCompile(`(?:^|\s)(?:(?:发布时间|发布日期)\s*[:：]?|时间\s*[:：])\s*` + calendarDay + `(?:$|\s|来源|[0-2][0-9]:)`)
	sourceDate = regexp.MustCompile(`^` + calendarDay + `\s*(?:(?:[01]?[0-9]|2[0-3]):[0-5][0-9](?::[0-5][0-9])?\s*)?来源\s*[:：]`)
)

// HeaderPublication examines labelled dates and standalone byline dates.
// A repeated headline (desktop and mobile layouts) anchors both bylines.
// A conflict must not be resolved by the URL or a proposed publication date.
func HeaderPublication(lines []Paragraph, heading int, title string) (*Publication, bool) {
	var found *Publication
	anchor := heading
	for i, line := range lines {
		text := line.Text
		if i < 12 && text != "" && (text == title || strings.HasPrefix(title, text+"-") ||
			heading >= 0 && heading < len(lines) && text == lines[heading].Text) {
			anchor = i
		}
		near := anchor >= 0 && i >= anchor-1 && i <= anchor+5
		if !near && i >= 4 || len(text) > 320 {
			continue
		}
		if i+1 < len(lines) && len(lines[i+1].Text) < 160 && (strings.HasPrefix(lines[i+1].Text, "来源") || strings.HasSuffix(text, "：") || strings.HasSuffix(text, ":") || text == "发布日期" || text == "发布时间") {
			text += " " + lines[i+1].Text
		}
		day, literal := "", ""
		for _, pattern := range []*regexp.Regexp{headerDate, sourceDate} {
			if match := pattern.FindStringSubmatch(text); match != nil {
				if d, err := time.Parse("2006/1/2", strings.Join(match[1:], "/")); err == nil {
					day, literal = d.Format(time.DateOnly), strings.TrimSpace(match[0])
					break
				}
			}
		}
		if day == "" && near && i != anchor {
			for _, layout := range []string{"January 2, 2006", "Jan 2, 2006"} {
				if d, err := time.Parse(layout, text); err == nil {
					day, literal = d.Format(time.DateOnly), text
					break
				}
			}
		}
		if day != "" {
			if found != nil && found.Value != day {
				return nil, true
			}
			found = &Publication{Value: day, Evidence: "header " + literal}
		}
	}
	return found, false
}
