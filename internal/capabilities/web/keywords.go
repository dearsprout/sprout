package web

import (
	"net/url"
	"regexp"
	"strings"
)

// These drivers search for literal keywords. Keep the original query for
// providers that interpret it, the response, and the per-source cache key.
func keywordEngine(engine string) bool {
	switch engine {
	case "hn", "github", "arxiv", "gdelt", "wikipedia":
		return true
	}
	return false
}

const (
	yearNumber     = `\b(?:19|20)\d{2}\b`
	monthNumber    = `(?:1[0-2]|0?[1-9])`
	dayNumber      = `(?:3[01]|[12]\d|0?[1-9])`
	monthName      = `(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.?`
	dayName        = dayNumber + `(?:st|nd|rd|th)?\b`
	rangeSeparator = `\s*(?:至|到|[-–—~～]|\.\.|\bto\b|\bthrough\b)\s*`
	clockTime      = `(?:[01]?\d|2[0-3])[:：][0-5]\d(?::[0-5]\d)?`
)

// A month name needs a date, and a bare number needs a year or an
// explicit calendar unit. In particular, 6.3 and 5090 are not dates.
var datePart = `(?:` + strings.Join([]string{
	`\b` + monthName + `\s+(?:` + yearNumber + `|` + dayName + `(?:` + rangeSeparator + dayName + `)?(?:,?\s+` + yearNumber + `)?)`,
	// A word boundary alone would take the 3 from "GPT-6.3 December 2026".
	`(?:^|\s)` + dayName + `(?:` + rangeSeparator + dayName + `)?\s+` + monthName + `,?\s+` + yearNumber,
	yearNumber + `[-/.]` + monthNumber + `(?:[-/.]` + dayNumber + `(?:T` + clockTime + `(?:Z|[+-]\d\d:\d\d)?)?)?\b`,
	`\b` + dayNumber + `[-/]` + dayNumber + `[-/]` + yearNumber,
	yearNumber + `(?:\s*年)?`,
	`\b` + monthNumber + `\s*月(?:\s*` + dayNumber + `(?:` + rangeSeparator + dayNumber + `)?\s*[日号])?`,
	`\b` + dayNumber + `[日号]`,
	`[（(]?(?:星期|周|礼拜)[一二三四五六日天][）)]?|全天|上午|下午|中午|凌晨|早上|傍晚|晚上|今晚|今天|昨天|今日|昨日`,
	`\b(?:mon(?:day)?|tue(?:sday)?|wed(?:nesday)?|thu(?:rsday)?|fri(?:day)?|sat(?:urday)?|sun(?:day)?|morning|afternoon|evening|tonight|today|yesterday)\b[.,]?`,
	`\b` + clockTime + `(?:\s*[ap]m)?\b`,
	`\b(?:[01]?\d|2[0-3])\s*(?:[ap]m\b|[时点](?:\d{1,2}分?|半)?)`,
}, "|") + `)`

var (
	dateExpression = regexp.MustCompile(`(?i)(?:\bfrom\s+|从)?` + datePart + `(?:` + rangeSeparator + datePart + `)*`)
	siteOperator   = regexp.MustCompile(`(?i)(?:^|\s)(-?)site:\s*(?:https?://)?(?:\*\.)?([^/:\s]+)\S*`)
	filterOperator = regexp.MustCompile(`(?i)(?:^|\s)-?(?:filetype|ext|before|after|since|until|source):\s*\S+`)
	fieldOperator  = regexp.MustCompile(`(?i)(?:^|\s)(?:all)?(?:intitle|inurl|intext):`)
)

func keywords(text string) string {
	text = siteOperator.ReplaceAllString(text, " ")
	text = filterOperator.ReplaceAllString(text, " ")
	text = fieldOperator.ReplaceAllString(text, " ")
	text = dateExpression.ReplaceAllString(text, " ")
	return strings.Join(strings.Fields(text), " ")
}

// Match article URLs, not feed endpoints: a subscription can aggregate
// several publishers. A suffix must start at a DNS label boundary.
func matchesSites(raw string, sites [][]string) bool {
	if len(sites) == 0 {
		return true
	}
	u, _ := url.Parse(raw) // already canonical
	host := u.Hostname()
	limited, included := false, false
	for _, site := range sites {
		domain := strings.TrimSuffix(strings.ToLower(site[2]), ".")
		match := host == domain || strings.HasSuffix(host, "."+domain)
		if site[1] == "-" {
			if match {
				return false
			}
		} else {
			limited = true
			included = included || match
		}
	}
	return !limited || included
}
