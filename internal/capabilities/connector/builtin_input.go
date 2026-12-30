package connector

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type fields map[string]json.RawMessage

func (f fields) shape(required, optional string) bool {
	keys := strings.Fields(required)
	for _, k := range keys {
		if f[k] == nil {
			return false
		}
	}
	keys = append(keys, strings.Fields(optional)...)
	for k, v := range f {
		if !slices.Contains(keys, k) || (string(v) == "null" && k != "due") {
			return false
		}
	}
	return true
}

func (f fields) text(k string) string { var s string; _ = json.Unmarshal(f[k], &s); return s }

func (f fields) bool(k string) bool { return string(f[k]) == "true" }

func (f fields) number(k string, min, max float64, integer bool) bool {
	if f[k] == nil {
		return true
	}
	if integer {
		v, e := strconv.ParseInt(string(f[k]), 10, 64)
		return e == nil && float64(v) >= min && float64(v) <= max
	}
	v, e := strconv.ParseFloat(string(f[k]), 64)
	return e == nil && v >= min && v <= max
}

func (f fields) checkText() bool {
	for k, raw := range f {
		switch k {
		case "allDay", "completed":
			if string(raw) != "true" && string(raw) != "false" {
				return false
			}
		case "title", "query", "calendarId", "eventId", "reminderId", "listId", "notes", "location", "url", "questionUrl":
			var s string
			if json.Unmarshal(raw, &s) != nil || strings.ContainsRune(s, 0) {
				return false
			}
			switch k {
			case "notes":
				if utf8.RuneCountInString(s) > 1000 {
					return false
				}
			case "location":
				if utf8.RuneCountInString(s) > 500 {
					return false
				}
			case "url", "questionUrl":
				u, err := url.Parse(s)
				if err != nil || u.User != nil || u.Hostname() == "" || !slices.Contains([]string{"http", "https"}, u.Scheme) || len(s) > 2048 {
					return false
				}
				if k == "questionUrl" && (!slices.Contains([]string{"zhihu.com", "www.zhihu.com"}, u.Host) || !questionPath.MatchString(u.Path)) {
					return false
				}
			default:
				if !validIDText(s) || utf8.RuneCountInString(s) > 512 {
					return false
				}
			}
		}
	}
	return true
}

func (f fields) date(k string) bool {
	if f[k] == nil {
		return true
	}
	s := f.text(k)
	_, ok := deviceDate(s, len(s) == 10)
	return ok
}

// Each connector declares its input and any live or offline phone results
// together. Missing result handlers never grant access to a device response.
type operation struct {
	validate func(string, fields) error
	live     func(*deviceReply, map[string]any) (json.RawMessage, error)
	snapshot func(DeviceSnapshot, fields, func(...string) bool, map[string]any)
}

type builtin struct {
	operations map[string]operation
	unknown    error
}

var builtins = map[string]builtin{
	"calendar":      {operations: calendarOperations},
	"reminders":     {operations: reminderOperations},
	"maps":          {operations: mapOperations},
	"zhihu":         {operations: zhihuOperations, unknown: ErrInvalidInvocation},
	"mail":          {operations: mailOperations},
	"ctrip":         {operations: ctripOperations},
	"weread":        {operations: wereadOperations},
	"kuaidi100":     {operations: parcelOperations},
	"netease_music": {operations: musicOperations},
}

func (f fields) invalid(op string) error {
	if err := f.pagination(); err != nil {
		return err
	}
	return invalid(op + " 参数不符，请按 connector.list_commands 提供的必填字段和类型调用")
}

func device(required, optional string, check func(fields) bool) func(string, fields) error {
	return func(op string, f fields) error {
		if f.shape(required, optional) && f.checkText() && (check == nil || check(f)) {
			return nil
		}
		// A rejected device request also reports malformed pagination first.
		return f.invalid(op)
	}
}

func (i Invocation) ValidateBuiltin(operation string) error {
	obj, err := parseObject(i.Arguments)
	if err != nil {
		return ErrInvalidInvocation
	}
	if i.AccountID != "" {
		return fmt.Errorf("%w: 内置连接器不接受 account_id，请移除该字段", ErrInvalidInvocation)
	}

	family, member, qualified := strings.Cut(operation, ".")
	group := builtins[family]
	if spec, ok := group.operations[member]; ok {
		return spec.validate(operation, fields(obj))
	}
	if group.unknown != nil && qualified {
		return group.unknown
	}
	return fields(obj).invalid(operation)
}
