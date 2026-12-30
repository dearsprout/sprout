package tools

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

// Describe only the catalog-bound invocation, excluding credentials and free-form summaries.
func describeInvocation(a *p.Action, plan cc.InvocationPlan, input cc.Invocation) {
	if input.Argv != nil {
		a.ExternalWrite = !strings.HasSuffix(plan.Method, ".read")
		if p.RequiresScreen(plan.Method) {
			a.ScreenOnly = true
			return
		}
		// Options carry titles, bodies and queries. Only the command words of
		// a change say what kind of operation this is.
		for _, word := range input.Argv {
			if !a.ExternalWrite || strings.HasPrefix(word, "-") {
				break
			}
			if p.RequiresScreen(word) {
				a.ScreenOnly = true
				return
			}
		}
		raw, _ := json.Marshal(map[string]any{"connector": a.Origin, "binary": plan.Binary, "argv": input.Argv, "method": plan.Method})
		a.Operation = string(raw)
		return
	}
	var args map[string]any
	if len(input.Arguments) > 0 {
		d := json.NewDecoder(bytes.NewReader(input.Arguments))
		d.UseNumber()
		if d.Decode(&args) != nil {
			a.ScreenOnly = true
			return
		}
	}
	if len(plan.ResolvedMail) > 0 {
		var mail map[string]any
		if json.Unmarshal(plan.ResolvedMail, &mail) != nil || mail == nil {
			a.ScreenOnly = true
			return
		}
		if args == nil {
			args = make(map[string]any)
		}
		args["resolvedMail"] = mail
	}
	names := []string{plan.Method, input.Command}
	for _, name := range names {
		if p.RequiresScreen(name) {
			a.ScreenOnly = true
			return
		}
	}
	switch plan.Method {
	case "mail.send", "calendar.manage", "reminders.manage":
		a.ExternalWrite = true
	default:
		a.ExternalWrite = externalWrite.MatchString(strings.Join(names, " ")) || plan.Mode == p.Ask && !strings.HasSuffix(plan.Method, ".read")
	}
	raw, err := json.Marshal(map[string]any{"connector": a.Origin, "account": plan.Account, "method": plan.Method, "command": input.Command, "arguments": reviewArguments("", args)})
	if err == nil {
		a.Operation = string(raw)
	}
}

var (
	externalWrite  = regexp.MustCompile(`(?i)publish|upload|(?:^|[ ._-])send(?:$|[ ._-])|发布|上传`)
	credentialKey  = regexp.MustCompile(`(?i)password|passwd|passphrase|authorization|headers?|cookie|credential|secret|token|api[_-]?key|private[_-]?key|access[_-]?key|signature|密钥|密码|口令|凭证`)
	credentialText = regexp.MustCompile(`(?i)(?:bearer\s+|(?:password|passwd|token|secret|api[_-]?key|cookie|signature|密钥|密码|口令)\s*[=:：]\s*)[^\s&]+|(?:https?://)[^/\s@]+@|\bsk-[\w-]{10,}`)
)

func reviewArguments(field string, value any) any {
	if credentialKey.MatchString(field) {
		return "[凭据已隐藏]"
	}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			v[key] = reviewArguments(key, item)
		}
	case []any:
		for i, item := range v {
			v[i] = reviewArguments(field, item)
		}
	case string:
		if strings.Contains(v, "-----BEGIN ") {
			return "[密钥已隐藏]"
		}
		s := credentialText.ReplaceAllString(v, "[凭据已隐藏]")
		switch strings.ToLower(field) {
		case "body", "content", "text", "description", "message", "notes", "html":
			if r := []rune(s); len(r) > 600 {
				return string(r[:600]) + "…[正文已截断]"
			}
		}
		return s
	}
	return value
}
