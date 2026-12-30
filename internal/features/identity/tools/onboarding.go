package tools

import (
	"context"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/features/identity"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (r *Tools) RegisterIdentity(documents *identity.Documents) {
	r.Add("onboarding.update_identity", "tools/onboarding-update-identity", tooldata.Use(tooldata.Change, tooldata.Root, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 onboarding.update_identity", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Optional("name"), rttool.Optional("vibe")}, func(ctx context.Context, w assistantdata.Invocation, args rttool.Arguments) (any, error) {
		if !w.InteractiveChat() {
			return nil, rttool.InputError("the current user must choose the identity in chat")
		}
		update := identity.Update{}
		for _, field := range []struct {
			key    string
			target **string
		}{
			{"name", &update.Name},
			{"vibe", &update.Vibe},
		} {
			if !args.Has(field.key) {
				continue
			}
			choice := strings.TrimSpace(args.Text(field.key))
			if choice == "" || !strings.Contains(w.UserRequest(), choice) {
				return nil, rttool.InputError("use the exact choice explicitly provided in the current turn")
			}
			*field.target = &choice
		}
		if update.Name == nil && update.Vibe == nil {
			return nil, rttool.InputError("provide an explicitly chosen name or vibe")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		profile, err := documents.Update(update)
		if errors.Is(err, recorderr.ErrInvalid) {
			return nil, rttool.InputError("invalid assistant name or vibe")
		}
		if err != nil {
			return nil, err
		}
		if update.Name != nil {
			if store, ok := r.Store.(interface {
				OnboardingNamed(context.Context, workdata.Work) error
			}); ok {
				if err := store.OnboardingNamed(ctx, w.Work); err != nil {
					return nil, err
				}
			}
		}
		return map[string]string{"name": profile.Name, "vibe": profile.Vibe}, nil
	})
}
