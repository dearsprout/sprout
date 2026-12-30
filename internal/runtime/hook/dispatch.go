package hook

import (
	"context"
	"errors"
	"strings"
	"time"
)

func Match(pattern, name string) bool {
	return pattern == name || strings.HasSuffix(pattern, ".*") && strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
}
func Dispatch(ctx context.Context, bindings []Hook, p Payload) (Decision, error) {
	out := Decision{Verdict: Next}
	for _, b := range bindings {
		if b.Event != p.Event || b.Match != "" && !Match(b.Match, p.Tool) {
			continue
		}
		if b.Handler == nil {
			return Decision{Verdict: Deny}, errors.New("nil hook")
		}
		budget := b.Timeout
		if budget <= 0 {
			budget = 5 * time.Second
		}
		limited, cancel := context.WithTimeout(ctx, budget)
		d, err := b.Handler(limited, p)
		if err == nil {
			err = limited.Err()
		}
		cancel()
		if err != nil {
			return Decision{Verdict: Deny}, err
		}
		if p.Event != PostToolUse && (d.Verdict == Wait || d.Verdict == Deny) {
			if d.Verdict == Wait && d.Ref == "" {
				return Decision{}, errors.New("missing wait reference")
			}
			return d, nil
		}
		if p.Event != PreToolUse {
			continue
		}

		if d.Verdict != Next && d.Verdict != Allow && d.Verdict != "" {
			return Decision{Verdict: Deny}, errors.New("invalid hook verdict")
		}
		if len(d.Rewrite) > 0 {
			out.Rewrite = d.Rewrite
			p.Arguments = d.Rewrite
		}
	}
	return out, nil
}
