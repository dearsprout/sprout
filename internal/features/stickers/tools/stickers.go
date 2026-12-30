package tools

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	role "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/stickers"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Reader func(context.Context, string, string) (data []byte, workspaceSVG bool, err error)

type item struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Favorite    bool   `json:"favorite"`
	CreatedBy   string `json:"createdBy"`
}
type results struct {
	Stickers []item `json:"stickers"`
	Note     string `json:"note,omitempty"`
}

// Match a compact Chinese query such as “开心小狗” across the title and
// description without treating an isolated shared character as a hit.
func matchesTerm(body, term string) bool {
	if strings.Contains(body, term) {
		return true
	}
	word := []rune(term)
	if len(word) < 4 || len(word) > 32 {
		return false
	}
	for _, r := range word {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
	}
	ends := make([]bool, len(word)+1)
	ends[0] = true
	for i := 0; i < len(word); i++ {
		if !ends[i] {
			continue
		}
		for j := i + 2; j <= len(word); j++ {
			if strings.Contains(body, string(word[i:j])) {
				ends[j] = true
			}
		}
	}
	return ends[len(word)]
}

func search(all []data.Sticker, a rttool.Arguments) (results, error) {
	limit := a.Integer("limit")
	if !a.Has("limit") {
		limit = 12
	}
	if limit < 1 || limit > 50 {
		return results{}, rttool.InputError("limit 请填 1 到 50")
	}
	query := strings.ToLower(strings.TrimSpace(a.Text("query")))
	terms := strings.FieldsFunc(query, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSpace(r) })
	matches, recent := []item{}, []item{}
	for _, s := range all {
		if a.Has("favorite") && a.Boolean("favorite") != s.Favorite {
			continue
		}
		entry := item{s.ID, s.Title, s.Description, s.Favorite, s.CreatedBy}
		if len(recent) < int(limit) {
			recent = append(recent, entry)
		}
		body := strings.ToLower(s.Title + " " + s.Description)
		hit := true
		for _, term := range terms {
			if !matchesTerm(body, term) {
				hit = false
				break
			}
		}
		if hit {
			matches = append(matches, entry)
		}
		if len(matches) >= int(limit) {
			break
		}
	}
	if len(matches) == 0 && query != "" {
		return results{recent, "没有精确匹配，以下是最近的表情包。"}, nil
	}
	return results{Stickers: matches}, nil
}

func Register(r *role.Registration, s *stickers.Service, read Reader) {
	add := func(name, title string, mode tooldata.Mode, fields []rttool.Field, fn role.Handler) {
		timeout := tooldata.Standard
		if name == "create" {
			timeout = 70 * time.Second
		}
		entry := role.MakeEntry("sticker."+name, "tools/sticker-"+name, tooldata.Use(mode, tooldata.Foreground, tooldata.Deferred, timeout, tooldata.Show(tooldata.Plain, title, tooldata.Generic, tooldata.NoActivity)), fields, func(ctx context.Context, w role.Invocation, a rttool.Arguments) (any, error) {
			out, err := fn(ctx, w, a)
			switch {
			case errors.Is(err, data.ErrNotFound), errors.Is(err, record.ErrNotFound):
				return nil, rttool.InputError("找不到这张表情包，请重新查找。")
			case errors.Is(err, record.ErrInvalid):
				return nil, rttool.InputError(err.Error())
			}
			return out, err
		})
		entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
		r.Entries.Set(entry.Spec.Name, entry)
	}
	add("list", "查找表情包", tooldata.Serial, []rttool.Field{rttool.Optional("query"), {Name: "favorite", Kind: "boolean"}, {Name: "limit", Kind: "integer"}}, func(ctx context.Context, _ role.Invocation, a rttool.Arguments) (any, error) {
		list, err := s.List(ctx)
		if err != nil {
			return nil, err
		}
		return search(list, a)
	})
	title, description, id := rttool.Optional("title"), rttool.Optional("description"), rttool.Required("sticker_id")
	add("create", "制作表情包", tooldata.Change, []rttool.Field{rttool.Optional("source"), rttool.Optional("svg"), title, description, {Name: "remove_background", Kind: "boolean"}}, func(ctx context.Context, w role.Invocation, a rttool.Arguments) (any, error) {
		if a.Has("source") == a.Has("svg") {
			return nil, rttool.InputError("请在 source 和 svg 中选一项。")
		}
		svg := a.Has("svg")
		raw := []byte(a.Text("svg"))
		if !svg {
			src := a.Text("source")
			var err error
			if id, ok := strings.CutPrefix(src, "sticker:"); ok {
				raw, err = s.Source(ctx, id)
			} else {
				raw, svg, err = read(ctx, w.SessionID, src)
			}
			if err != nil {
				return nil, err
			}
		}
		entry, note, err := s.Create(ctx, w.Work, raw, svg, a.Boolean("remove_background"), a.Text("title"), a.Text("description"))
		if err != nil {
			return nil, err
		}
		return struct {
			data.Sticker
			Token string `json:"embed_token"`
			Note  string `json:"note,omitempty"`
		}{entry, data.Token(entry.ID), note}, nil
	})
	add("send", "发送表情包", tooldata.Change, []rttool.Field{id}, func(ctx context.Context, w role.Invocation, a rttool.Arguments) (any, error) {
		key := a.Text("sticker_id")
		return map[string]any{"sticker_id": key, "sent": true}, s.Send(ctx, w.Work, key)
	})
	add("update", "修改表情包", tooldata.Change, []rttool.Field{id, title, description}, func(ctx context.Context, w role.Invocation, a rttool.Arguments) (any, error) {
		p := data.StickerChange{}
		if a.Has("title") {
			v := a.Text("title")
			p.Title = &v
		}
		if a.Has("description") {
			v := a.Text("description")
			p.Description = &v
		}
		return s.Edit(ctx, a.Text("sticker_id"), p, &w.Work)
	})
	add("delete", "删除表情包", tooldata.Change, []rttool.Field{id}, func(ctx context.Context, w role.Invocation, a rttool.Arguments) (any, error) {
		key := a.Text("sticker_id")
		return map[string]any{"sticker_id": key, "deleted": true}, s.Remove(ctx, w.Work, key)
	})
}
