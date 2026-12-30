package connector

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validLine(s string, n int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= n && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	}) < 0
}

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalidInvocation, reason) }

var privateQuery = regexp.MustCompile("(?i)([0-9０-９][ +().-]*){9,}|身份证|护照|证件|手机号|电话|邮箱|@|https?://|密码|验证码|wrk-")

func (f fields) line(key string, n int) bool { return validLine(f.text(key), n) }

func (f fields) query() bool {
	return f.line("query", 180) && !privateQuery.MatchString(f.text("query"))
}

func (f fields) pagination() error {
	if !f.number("limit", 1, 20, true) || !f.number("offset", 0, 1000000, true) {
		return invalid("limit 须为 1–20 的整数，offset 须为非负整数，按返回的 nextOffset 翻页")
	}
	return nil
}

// The order is observable: paging errors precede connector-specific checks,
// followed by the field set, value checks and detailed nested validation.
type serviceRule struct {
	required, optional string
	before             func(fields) error
	check              func(fields) bool
	message            string
	after              func(fields) error
}

func service(r serviceRule) operation {
	return operation{validate: func(op string, f fields) error {
		if err := f.pagination(); err != nil {
			return err
		}
		if r.before != nil {
			if err := r.before(f); err != nil {
				return err
			}
		}
		if !f.shape(r.required, r.optional) || r.check != nil && !r.check(f) {
			if r.message != "" {
				return invalid(r.message)
			}
			return invalid(op + " 参数不符，请按 connector.list_commands 提供的必填字段和类型调用")
		}
		if r.after != nil {
			return r.after(f)
		}
		return nil
	}}
}

func paged() operation { return service(serviceRule{optional: "offset limit"}) }
