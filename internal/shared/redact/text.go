// Package redact masks common inline credentials without interpreting commands.
package redact

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

const credentialKey = `(?:authorization|api[_-]?key|signature|access[_-]?key|client[_-]?secret|(?:access[_-]?|refresh[_-]?)?token|passwd|password|secret|cookie|credential|private[_-]?key|密钥|密码|口令)`

var (
	// In a sentence a bare field name does not introduce a value. Require
	// an assignment, header delimiter or explicit long command option.
	credentials  = regexp.MustCompile(`(?i)(?:(` + credentialKey + `["']?\s*[:=：]\s*|--` + credentialKey + `\s+)(?:(?:bearer|basic)\s+)?)(?:"[^"]*"|'[^']*'|[^\s&"',;]+)`)
	privateBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	explicit     = regexp.MustCompile(`(?i:\b(?:bearer|basic)[ \t]+[A-Za-z0-9._~+/=-]+|[a-z][a-z0-9+.-]*://[^/\s@"']+@)|\b(?:sk-[\w-]{10,}|gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[\w]{16,}|(?:AKIA|ASIA)[A-Z0-9]{16}\b|AIza[\w-]{30,}|xox[abprs]-[\w-]{10,}|eyJ[\w-]{5,}\.[\w-]{3,}\.[\w-]{6,}|glpat-[\w-]{10,}|npm_[A-Za-z0-9]{12,}|hf_[A-Za-z0-9]{12,})`)
	basicArg     = regexp.MustCompile(`((?:^|\s)(?:-u|--user|--proxy-user|--oauth2-bearer)(?:=|\s+))(?:"[^"]*"|'[^']*'|[^\s;|&]+)`)
	logField     = regexp.MustCompile(`(?i)(` + credentialKey + `\s+)(?:"[^"]*"|'[^']*'|[^\s&"',;]+)`)
	urlQuery     = regexp.MustCompile(`(?i)(https?://[^\s?#"']+)\?[^\s"']*`)
)

func Text(s string) string {
	s = basicArg.ReplaceAllString(privateBlock.ReplaceAllString(s, "[redacted]"), "${1}[redacted]")
	return Explicit(credentials.ReplaceAllStringFunc(s, func(match string) string {
		if strings.HasSuffix(match, "()") {
			return match
		}
		return credentials.ReplaceAllString(match, "$1[redacted]")
	}))
}
func Log(s string) string {
	s = logField.ReplaceAllStringFunc(Text(s), func(v string) string {
		if strings.HasSuffix(v, "=") {
			return v
		}
		return logField.ReplaceAllString(v, "${1}[redacted]")
	})
	return urlQuery.ReplaceAllString(s, "${1}?[redacted]")
}

// Explicit is for program output. Bare identifiers and assignments in
// source code are not credentials.
func Explicit(s string) string {
	return explicit.ReplaceAllString(privateBlock.ReplaceAllString(s, "[redacted]"), "[redacted]")
}

// Stream holds incomplete lines and unfinished private keys in memory only.
// Never publish a prefix to a poll or persist a partially redacted record.
type Stream struct {
	pending []byte
	inKey   bool
}

func (s *Stream) Push(chunk []byte, final bool) []byte {
	s.pending = append(s.pending, chunk...)
	end := len(s.pending)
	if !final {
		end = bytes.LastIndexByte(s.pending, '\n') + 1
	}
	if end == 0 {
		return nil
	}
	raw := string(s.pending[:end])
	s.pending = s.pending[end:]
	if s.inKey {
		loc := keyEnd.FindStringIndex(raw)
		if loc == nil {
			return nil
		}
		raw = raw[loc[1]:]
		s.inKey = false
	}
	if strings.Contains(raw, "PRIVATE KEY-----") {
		for _, loc := range privateBlock.FindAllStringIndex(raw, -1) {
			if !keyEnd.MatchString(raw[loc[0]:loc[1]]) {
				s.inKey = true
			}
		}
	}
	return []byte(Explicit(raw))
}

var keyEnd = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY-----`)

// JSON decodes escaped text before matching, keeping arbitrary precision numbers.
func JSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if d.Decode(&value) != nil {
		return nil
	}
	var clean func(any) any
	clean = func(v any) any {
		switch t := v.(type) {
		case string:
			return Explicit(t)
		case []any:
			for i := range t {
				t[i] = clean(t[i])
			}
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, item := range t {
				out[Explicit(k)] = clean(item)
			}
			return out
		}
		return v
	}
	b, _ := json.Marshal(clean(value))
	return b
}
