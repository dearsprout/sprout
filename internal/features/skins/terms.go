package skins

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

// Keep both collision checks and model context in the same stable order.
type term struct{ key, name string }

var termDefaults = []term{
	{"app", "应用"}, {"idea", "灵感"}, {"goal", "目标"}, {"tracking", "事项"}, {"library", "资源"}, {"feed", "动态"},
}

// Check the decoded object before schema validation so installation errors
// identify the offending key without echoing untrusted text back to the model.
func checkTerms(raw any) error {
	terms, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("terms 必须是功能名称对象")
	}
	for key := range terms {
		if !slices.ContainsFunc(termDefaults, func(d term) bool { return d.key == key }) {
			return fmt.Errorf("terms 中的键 %.32q 未知，只允许 app、idea、goal、tracking、library、feed", key)
		}
	}
	seen := make(map[string]string, len(termDefaults))
	for _, d := range termDefaults {
		name := d.name
		if value, present := terms[d.key]; present {
			name, ok = value.(string)
			if !ok {
				return fmt.Errorf("terms.%s 必须是字符串", d.key)
			}
			if n := utf8.RuneCountInString(name); n < 1 || n > 6 {
				return fmt.Errorf("terms.%s 的名称须为 1 到 6 个字符", d.key)
			}
			if strings.TrimSpace(name) != name {
				return fmt.Errorf("terms.%s 的名称首尾不能有空白", d.key)
			}
			for _, r := range name {
				if r != ' ' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
					return fmt.Errorf("terms.%s 的名称只能含文字、数字和中间的空格", d.key)
				}
			}
		}
		if other, exists := seen[name]; exists {
			return fmt.Errorf("terms.%s 和 terms.%s 的最终名称重复，都是「%s」", other, d.key, name)
		}
		seen[name] = d.key
	}
	return nil
}

// Publish only after a successful catalog or selection commit, under s.mu.
// Closing the channel wakes all active calls, including when reverting to defaults.
func (s *Service) publishTerms(id string) {
	terms := s.packages[id].Terms
	var labels []string
	for _, d := range termDefaults {
		if name := terms[d.key]; name != "" && name != d.name {
			labels = append(labels, d.name+"叫「"+name+"」")
		}
	}
	if joined := strings.Join(labels, "，"); joined != s.labels {
		s.labels = joined
		close(s.termsChanged)
		s.termsChanged = make(chan struct{})
	}
}

// TermGuidance renders the live labels with the caller's captured prompt.
func (s *Service) TermGuidance(ctx context.Context) (string, <-chan struct{}) {
	s.mu.RLock()
	labels, changed := s.labels, s.termsChanged
	s.mu.RUnlock()
	if labels == "" {
		return "", changed
	}
	return strings.TrimSpace(fmt.Sprintf(promptdata.Resolve(ctx, "session/skin-terms"), labels)), changed
}
