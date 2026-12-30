package guard

import "strings"

func ShortText(n int, fields ...string) string {
	for _, s := range fields {
		if s == "" {
			continue
		}
		r := []rune(strings.Join(strings.Fields(s), " "))
		return string(r[:min(n, len(r))])
	}
	return ""
}
