package files

import (
	"bytes"
	"fmt"
	"strings"
)

func ReplaceText(src []byte, q ModelFileRequest) ([]byte, int, error) {
	if q.OldText == "" || q.StartLine < 0 || q.EndLine < 0 || q.EndLine > 0 && q.EndLine < q.StartLine {
		return nil, 0, ErrInvalid
	}
	lo, hi := 0, len(src)
	line := int64(1)
	for i, b := range src {
		if b != '\n' {
			continue
		}
		if line == q.EndLine {
			hi = i + 1
			break
		}
		line++
		if line == q.StartLine {
			lo = i + 1
		}
	}
	if line < q.StartLine {
		return nil, 0, ErrTextNotFound
	}
	part := src[lo:hi]
	needle := []byte(q.OldText)
	first := bytes.Index(part, needle)
	if first < 0 {
		return nil, 0, ErrTextNotFound
	}
	if !q.ReplaceAll && bytes.Contains(part[first+1:], needle) {
		var hint strings.Builder
		for pos, n := first, 0; pos >= 0 && n < 5; n++ {
			at := lo + pos
			start := bytes.LastIndexByte(src[:at], '\n') + 1
			end := bytes.IndexByte(src[at:], '\n')
			if end < 0 {
				end = len(src) - at
			}
			fmt.Fprintf(&hint, " line %d: %.100s", bytes.Count(src[:at], []byte{'\n'})+1, src[start:at+end])
			next := bytes.Index(part[pos+1:], needle)
			if next < 0 {
				break
			}
			pos += next + 1
		}
		return nil, 0, fmt.Errorf("ambiguous_match:%s. Narrow start_line/end_line or include more context", hint.String())
	}
	n := bytes.Count(part, needle)
	if len(src)+n*(len(q.NewText)-len(needle)) > MaxFileBytes {
		return nil, 0, ErrTooLarge
	}
	out := bytes.Clone(src[:lo])
	out = append(out, bytes.ReplaceAll(part, needle, []byte(q.NewText))...)
	return append(out, src[hi:]...), n, nil
}
