package connector

import (
	"fmt"
	"regexp"
	"strings"
)

var questionPath = regexp.MustCompile(`^/question/[0-9]+/?$`)

var zhihuOperations = map[string]operation{
	"search":           zhihu("query", "limit", 10),
	"hot_list":         zhihu("", "limit", 30),
	"collections":      zhihu("", "limit", 50),
	"favlists":         zhihu("", "limit", 50),
	"question_answers": zhihu("questionUrl", "offset limit", 50),
	"favlist_contents": zhihu("favlistUrlToken", "offset limit", 50),
	"followees":        zhihu("", "offset limit", 50),
}

func zhihu(required, optional string, maxLimit int) operation {
	return operation{validate: func(op string, f fields) error {
		if !f.number("limit", 1, float64(maxLimit), true) {
			return fmt.Errorf("%w: %s 的 limit 须为 1–%d 的 JSON 整数，例如 {\"limit\":10}，不要加引号。也可省略 limit", ErrInvalidInvocation, op, maxLimit)
		}
		if f["offset"] != nil && optional == "limit" {
			return fmt.Errorf("%w: %s 不接受 offset，请移除该字段", ErrInvalidInvocation, op)
		}
		if !f.number("offset", 0, 1<<53, true) {
			return fmt.Errorf("%w: offset 须为非负 JSON 整数，翻页时使用上次返回的 nextOffset", ErrInvalidInvocation)
		}
		if !f.shape(required, optional) || !f.checkText() || !f.number("favlistUrlToken", 1, 1<<63, true) {
			return fmt.Errorf("%w: %s 参数不符，请按 connector.list_commands 的说明传入 %s", ErrInvalidInvocation, op, strings.TrimSpace(required+" "+optional))
		}
		return nil
	}}
}
