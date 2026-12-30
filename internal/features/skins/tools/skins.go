// Package tools exposes skin design and foreground selection.
package tools

import (
	"context"
	"errors"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/skins"
	skindata "github.com/dearsprout/sprout/internal/features/skins/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type item struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Terms       map[string]string `json:"terms,omitempty"`
	Source      string            `json:"source"`
}

func canDesign(w workdata.Work) bool {
	return w.InteractiveChat() || w.CanCoordinate() && !w.Scheduled && !w.BackgroundSilent && !w.DelegationContinuation &&
		(w.SessionKind == chatdata.SessionChat || w.SessionKind == chatdata.SessionSideChat)
}

func Register(r *assistantdata.Registration, s *skins.Service) {
	add := func(name, title string, mode tooldata.Mode, fields []rttool.Field, handler assistantdata.Handler) {
		entry := assistantdata.MakeEntry("skin."+name, "tools/skin-"+name, tooldata.Use(mode, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, title, tooldata.Generic, tooldata.NoActivity)), fields, handler)
		entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
		if name == "list" || name == "save" {
			entry.Scope = tooldata.Shared
			entry.Allowed = canDesign
		}
		if name == "list" {
			entry.Guidance = func(ctx context.Context, _ workdata.Work) string {
				text, _ := s.TermGuidance(ctx)
				return text
			}
		}
		r.Entries.Set(entry.Spec.Name, entry)
	}
	add("list", "查看皮肤", tooldata.Serial, nil, func(ctx context.Context, _ assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		view, err := s.List(ctx)
		if err != nil {
			return nil, err
		}
		out := struct {
			Selection skindata.Selection `json:"selection"`
			Skins     []item             `json:"skins"`
		}{Selection: view.Selection}
		for _, p := range view.Skins {
			out.Skins = append(out.Skins, item{p.ID, p.Name, p.Description, p.Terms, p.Source})
		}
		return out, nil
	})
	source, color := rttool.Optional("bubble_source"), rttool.Optional("bubble_color")
	source.Schema = map[string]any{"type": "string", "enum": []string{"skin", "avatar", "custom"}}
	color.Schema = map[string]any{"type": "string", "pattern": "^#[a-fA-F0-9]{6}$"}
	add("set", "更换皮肤", tooldata.Change, []rttool.Field{rttool.Optional("skin_id"), source, color}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		optional := func(key string) *string {
			if !a.Has(key) {
				return nil
			}
			value := a.Text(key)
			return &value
		}
		_, result, err := s.Set(ctx, nil, skins.Change{SkinID: optional("skin_id"), BubbleSource: optional("bubble_source"), BubbleColor: optional("bubble_color")}, &w.Work)
		switch {
		case errors.Is(err, record.ErrInvalid):
			return nil, rttool.InputError("请至少提供 skin_id、bubble_source（skin、avatar 或 custom）或 bubble_color（#RRGGBB）中的一项，并检查取值")
		case errors.Is(err, record.ErrNotFound):
			return nil, rttool.InputError("找不到该皮肤，请先用 skin.list 查看可用的 id")
		case errors.Is(err, record.ErrConflict):
			return nil, rttool.InputError("皮肤设置已变化，请重新查看后再设置")
		}
		return result, err
	})
	add("save", "安装皮肤", tooldata.Change, []rttool.Field{rttool.Required("skin_id")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		id := a.Text("skin_id")
		result, err := s.Save(ctx, id, &w.Work)
		if err != nil {
			return nil, rttool.InputError(err.Error())
		}
		return result, nil
	})
}
