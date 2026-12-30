package contract

import (
	"unicode/utf8"
)

func Trim(text string, budget int) string {
	if len(text) <= budget {
		return text
	}
	for budget > 0 && !utf8.RuneStart(text[budget]) {
		budget--
	}
	return text[:budget] + " …[已截断]"
}
