package activity

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

// Redact before clipping so truncation cannot leave a partial credential.
func ApprovalFacts(in data.ApprovalInput) data.ApprovalInput {
	in.Host = ""
	if in.Category == "websites" {
		if site, err := url.Parse(in.Origin); err == nil {
			in.Host = site.Hostname()
		}
	}
	in.Summary = data.Clip(redact.Text(in.Summary), 4096)
	in.Request = data.Clip(redact.Text(in.Request), 1200)
	in.Task = data.Clip(redact.Text(in.Task), 120)
	return in
}

func approvalLine(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= limit &&
		!strings.ContainsAny(s, "\u2028\u2029") && !strings.ContainsFunc(s, unicode.IsControl) && redact.Text(s) == s
}

// Reject suffix and prefix matches such as example.org.evil.test.
func mentionsHost(title, host string) bool {
	if host == "" {
		return false
	}
	domainByte := func(c byte) bool {
		return c == '.' || c == '-' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
	}
	for start := 0; start < len(title); {
		i := strings.Index(title[start:], host)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(host)
		if (i == 0 || !domainByte(title[i-1])) && (end == len(title) || !domainByte(title[end])) {
			return true
		}
		start = end
	}
	return false
}
