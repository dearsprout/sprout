package process

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	"strings"
	"unicode/utf8"
)

// ToolReply bounds only the model tool receipt. Full output stays in the host
// log and completion outbox. Even worst-case JSON escaping fits the registry's
// 512KiB envelope; NUL is normalized identically before persistence/replay.
func ToolReply(result execcontract.Result) execcontract.Result {
	result = processdata.NormalizeOutput(result)
	bound := func(s string) string {
		s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
		const limit = 32 << 10
		if len(s) > limit {
			n := limit
			for n > 0 && !utf8.RuneStart(s[n]) {
				n--
			}
			s = s[:n]
			result.Truncated = true
		}
		return s
	}
	result.Stdout = bound(result.Stdout)
	result.Stderr = bound(result.Stderr)
	return result
}
