package contract

import "strings"

// Only an unambiguous standalone command to an active turn stops it.
// Qualifiers, quotations and requests to change direction stay ordinary input.
func IsStopInput(text string) bool {
	switch strings.ToLower(strings.TrimRight(strings.TrimSpace(text), "。！!.")) {
	case "停止", "停止生成", "停止回复", "停止当前任务", "取消当前任务", "停下", "别继续了", "stop", "/stop":
		return true
	}
	return false
}
