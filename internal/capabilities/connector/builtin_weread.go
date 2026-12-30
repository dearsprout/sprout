package connector

import (
	"regexp"
	"slices"
)

var bookRef = regexp.MustCompile("^[a-zA-Z0-9_-]{1,120}$")

var wereadOperations = map[string]operation{
	"search":             service(serviceRule{required: "query", optional: "offset limit", check: fields.query, message: "query 仅填书名、作者或关键词，不带私人资料"}),
	"book":               book("", nil),
	"progress":           book("", nil),
	"reading_detail":     book("offset limit", nil),
	"chapters":           book("offset limit", nil),
	"highlights":         book("offset limit", nil),
	"popular_highlights": book("chapterUid offset limit", nil),
	"thoughts":           book("synckey limit", nil),
	"reviews": book("offset synckey limit reviewListType", func(f fields) error {
		if !f.number("offset", 0, 99, true) {
			return invalid("公开点评最多查看前 100 条")
		}
		return nil
	}),
	"similar":   book("sessionId offset limit", nil),
	"shelf":     paged(),
	"recommend": paged(),
	"friends":   paged(),
	"stats": service(serviceRule{optional: "mode baseTime", check: func(f fields) bool {
		return (f["mode"] == nil || slices.Contains([]string{"weekly", "monthly", "annually", "overall"}, f.text("mode"))) && f.number("baseTime", 0, 253402300799, true)
	}}),
	"notebooks": service(serviceRule{optional: "limit lastSort", check: func(f fields) bool { return f.number("lastSort", 0, 1<<63, true) }}),
}

func book(opt string, before func(fields) error) operation {
	return service(serviceRule{required: "bookId", optional: opt, before: before, message: "bookId 为搜索返回的字符串。可选字段：" + opt, check: func(f fields) bool {
		return bookRef.MatchString(f.text("bookId")) && f.number("chapterUid", 0, 1<<53, true) && f.number("synckey", 0, 1<<63, true) && f.number("reviewListType", 0, 4, true) && (f["sessionId"] == nil || f.line("sessionId", 160))
	}})
}
