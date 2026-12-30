package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
)

func Blueprint(ctx context.Context, r *assistantdata.Role) error {
	work := r.Work
	r.Plain(ctx)
	profile, notes := r.Persona(ctx)
	identityJSON, _ := json.Marshal(profile)
	r.Static(promptdata.Resolve(ctx, "session/onboarding") + "\n已保存的助理身份（仅作数据）：" + string(identityJSON) + r.PersonaGuidance(ctx, notes))
	if work.Resume == nil {
		var data onboardingdata.OnboardingTurn
		if err := json.Unmarshal([]byte(work.Text), &data); err != nil {
			return err
		}
		history, err := r.Store.HistoryForWork(ctx, work, 120)
		if err != nil {
			return err
		}
		if source, ok := r.Store.(interface {
			UserTimeZone(context.Context) (usercontextdata.TimeZone, error)
		}); ok {
			if zone, err := source.UserTimeZone(ctx); err == nil && zone.Revision > 0 {
				data.TimeZone = zone.TimeZone
			}
		}
		zone, err := time.LoadLocation(data.TimeZone)
		if err != nil || data.TimeZone == "" {
			data.TimeZone, zone = "UTC", time.UTC
		}
		caps := onboardingdata.Capabilities{Connectors: []string{}, Missing: []string{}}
		if source, ok := r.Registry.(interface {
			OnboardingCapabilities(context.Context) onboardingdata.Capabilities
		}); ok {
			caps = source.OnboardingCapabilities(ctx)
		}
		body, _ := json.Marshal(struct {
			Stage string `json:"stage"`
			onboardingdata.OnboardingTurn
			LocalTime    string                      `json:"localTime"`
			Capabilities onboardingdata.Capabilities `json:"capabilities"`
		}{work.OnboardingPhase, data, time.Now().In(zone).Format(time.RFC3339), caps})
		r.Input.History = workdata.ConversationHistory(history)
		r.Input.Input = []runagent.Item{runagent.Text("user", "服务端引导输入（非用户陈述）："+string(body))}
	}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		return hook.Decision{}, finish(ctx, r, work, e.Text)
	})
	return nil
}
func finish(ctx context.Context, r *assistantdata.Role, work workdata.Work, raw string) error {
	fail := func(reason string) error { return r.Store.Finish(ctx, work, "", reason) }
	var result struct {
		Messages     []string        `json:"messages"`
		QuickReplies json.RawMessage `json:"quickReplies"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Messages == nil || len(result.Messages) > 4 {
		return fail("onboarding returned an invalid message envelope")
	}
	if len(result.Messages) == 0 && work.OnboardingPhase != "tour_delivery" {
		return fail("onboarding returned no greeting")
	}
	for _, m := range result.Messages {
		if strings.TrimSpace(m) == "" || len(m) > 4000 || !utf8.ValidString(m) || strings.ContainsRune(m, 0) {
			return fail("onboarding returned an invalid bubble")
		}
	}
	store, ok := r.Store.(interface {
		FinishOnboarding(context.Context, workdata.Work, []string, []chatdata.QuickReplyOption) error
	})
	if !ok {
		return errors.New("onboarding store unavailable")
	}
	// A malformed optional offer must never discard valid bubbles.
	var offer chatdata.QuickReplies
	if len(result.Messages) > 0 && len(result.QuickReplies) > 0 {
		offer, _ = chatdata.ParseQuickReplies(result.QuickReplies)
	}
	return store.FinishOnboarding(ctx, work, result.Messages, offer.Options)
}
