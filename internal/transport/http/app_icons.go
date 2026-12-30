package http

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (a *conversationRoutes) appIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(w, id) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	names, err := a.store.AppIconNames(r.Context(), []string{id})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.serveIcon(w, r, names[id])
}

func (a *conversationRoutes) serveIcon(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("Cache-Control", "private, no-cache")
	if !icons.Valid(name) {
		a.fail(w, r, recorderr.ErrNotFound)
		return
	}
	png, err := icons.PNG(name)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("ETag", strconv.Quote(icons.ETag(name)))
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "icon.png", time.Time{}, bytes.NewReader(png))
}

// Collect destinations by ID before reading. A history page can contain
// several cards for the same app. Never trust metadata from an old snapshot.
type appBatch struct {
	icons map[string][]**chatdata.AppIcon
	pages map[string][]*string
}

func (b *appBatch) add(id string, dst **chatdata.AppIcon) {
	*dst = nil
	if id != "" {
		if b.icons == nil {
			b.icons = make(map[string][]**chatdata.AppIcon)
		}
		b.icons[id] = append(b.icons[id], dst)
	}
}

func (b *appBatch) addSession(id string, icon **chatdata.AppIcon, page *string) {
	b.add(id, icon)
	*page = ""
	if id != "" {
		if b.pages == nil {
			b.pages = make(map[string][]*string)
		}
		b.pages[id] = append(b.pages[id], page)
	}
}

func (b *appBatch) session(s *chatdata.Session) {
	if s.Kind == chatdata.SessionApp {
		b.addSession(s.ID, &s.Icon, &s.Page)
	}
}

type messageIconBatch struct {
	appBatch
	ideas, posts iconNameBatch
}

type iconNameBatch map[string][]*string

func (b *iconNameBatch) add(id string, dst *string) {
	if *b == nil {
		*b = make(iconNameBatch)
	}
	(*b)[id] = append((*b)[id], dst)
}

func (b iconNameBatch) resolve(ctx context.Context, lookup func(context.Context, []string) (map[string]string, error)) error {
	if len(b) == 0 {
		return nil
	}
	names, err := lookup(ctx, slices.Collect(maps.Keys(b)))
	if err != nil {
		return err
	}
	for id, name := range names {
		if icons.Valid(name) {
			for _, dst := range b[id] {
				*dst = name
			}
		}
	}
	return nil
}

func (b *messageIconBatch) cards(refs []chatdata.Card) {
	for i := range refs {
		ref := &refs[i]
		ref.IconName = ""
		switch ref.Kind {
		case "app":
			b.add(ref.ID, &ref.Icon)
		case "idea":
			b.ideas.add(ref.ID, &ref.IconName)
		case "feed_post":
			b.posts.add(ref.ID, &ref.IconName)
		}
	}
}

func (a *conversationRoutes) resolveMessageIcons(ctx context.Context, b messageIconBatch) error {
	if err := b.ideas.resolve(ctx, a.store.IdeaIconNames); err != nil {
		return err
	}
	if err := b.posts.resolve(ctx, a.store.FeedPostIconNames); err != nil {
		return err
	}
	return a.resolveApps(ctx, b.appBatch)
}

func (a *conversationRoutes) resolveApps(ctx context.Context, b appBatch) error {
	if len(b.icons) == 0 {
		return nil
	}
	names, err := a.store.AppIconNames(ctx, slices.Collect(maps.Keys(b.icons)))
	if err != nil {
		return err
	}
	for id, name := range names {
		meta := &chatdata.AppIcon{URL: "/api/v1/apps/" + url.PathEscape(id) + "/_icon", ETag: icons.ETag(name)}
		for _, dst := range b.icons[id] {
			*dst = meta
		}
	}
	if len(b.pages) == 0 {
		return nil
	}
	pages, err := a.store.AppPages(ctx, slices.Collect(maps.Keys(b.pages)))
	if err != nil {
		return err
	}
	for id, page := range pages {
		for _, dst := range b.pages[id] {
			*dst = page
		}
	}
	return nil
}

func (a *conversationRoutes) messageIcons(ctx context.Context, list []chatdata.Message) error {
	b := messageIconBatch{}
	for i := range list {
		b.cards(list[i].Cards)
	}
	return a.resolveMessageIcons(ctx, b)
}

// Only decorate the outgoing event. Its persisted payload and sequence remain
// unchanged. Preserve unrelated message fields, including attachments.
func (a *conversationRoutes) eventIcons(ctx context.Context, events []chatdata.Event) error {
	b := messageIconBatch{}
	var apply []func() error
	for i := range events {
		e := &events[i]
		var field string
		var value any
		switch e.Type {
		case "message.created", "message.updated":
			if !bytes.Contains(e.Data, []byte(`"cards"`)) {
				continue
			}
			var m chatdata.Message
			if err := json.Unmarshal(e.Data, &m); err != nil {
				return err
			}
			b.cards(m.Cards)
			apply = append(apply, func() error {
				raw, err := json.Marshal(m)
				e.Data = raw
				return err
			})
			continue
		case "idea.updated":
			field, value = "app", new(chatdata.Session)
		case "app.updated":
			if !bytes.Contains(e.Data, []byte(`"iconChanged"`)) {
				continue
			}
			field, value = "icon", new(*chatdata.AppIcon)
		default:
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(e.Data, &data); err != nil {
			return err
		}
		if field != "icon" {
			if data[field] == nil {
				continue
			}
			if err := json.Unmarshal(data[field], value); err != nil {
				return err
			}
		}
		switch v := value.(type) {
		case *chatdata.Session:
			b.session(v)
		case **chatdata.AppIcon:
			var id string
			if err := json.Unmarshal(data["appId"], &id); err != nil {
				return err
			}
			b.add(id, v)
		}
		apply = append(apply, func() error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			data[field] = raw
			e.Data, err = json.Marshal(data)
			return err
		})
	}
	if err := a.resolveMessageIcons(ctx, b); err != nil {
		return err
	}
	for _, fn := range apply {
		if err := fn(); err != nil {
			return err
		}
	}
	return nil
}

func (a *conversationRoutes) writeSession(w http.ResponseWriter, r *http.Request, status int, payload any, s *chatdata.Session) {
	b := appBatch{}
	b.session(s)
	a.writeApps(w, r, status, payload, b)
}

func (a *conversationRoutes) writeApps(w http.ResponseWriter, r *http.Request, status int, payload any, b appBatch) {
	if err := a.resolveApps(r.Context(), b); err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, status, payload)
}
