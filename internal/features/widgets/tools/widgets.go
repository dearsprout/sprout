// Package tools binds the foreground chat's widget operations.
package tools

import (
	"context"
	"encoding/json"
	"io"
	"path"
	"strings"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/features/widgets"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type Files interface {
	Paths() workspacefs.Paths
	OpenFile(string) (workspacefs.File, workspacefs.Entry, error)
}

type receipt struct {
	ID        string `json:"widget_id"`
	Token     string `json:"embed_token"`
	Presented bool   `json:"presented"`
}

func Register(r *assistantdata.Registration, service widgets.Service, files Files) {
	add := func(entry assistantdata.Entry) {
		entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
		r.Entries.Set(entry.Spec.Name, entry)
	}
	widgetID := rttool.Required("widget_id")
	widgetID.Schema = map[string]any{"type": "string", "pattern": "^[0-9a-f]{32}$"}
	add(assistantdata.MakeEntry(data.Present, "tools/widget-present", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 widget.present", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{widgetID},
		func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			id := a.Text("widget_id")
			return receipt{id, data.Token(id), true}, service.Present(ctx, w.Work, id)
		}))

	read := assistantdata.MakeEntry(data.ReadHTML, "tools/widget-read", tooldata.Use(tooldata.Parallel, tooldata.Foreground, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.CardContent, "读取卡片", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{
		widgetID,
		{Name: "offset", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1}},
		{Name: "limit", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1, "maximum": widgets.MaxLines}},
	}, readHTML(service))
	add(read)

	create := func(name, prompt string, policy tooldata.Policy, fields ...rttool.Field) {
		fields = append(fields, rttool.Optional("display_text"), rttool.Optional("fallback_text"), rttool.Field{Name: "present_now", Kind: "boolean"})
		entry := assistantdata.MakeEntry(name, prompt, policy, fields, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			id, now := w.EffectID(), a.Boolean("present_now")
			out := receipt{id, data.Token(id), now}
			display, fallback := a.Text("display_text"), a.Text("fallback_text")
			if name == data.ReviseHTML {
				edits, err := decodeEdits(a["edits"])
				if err != nil {
					return nil, err
				}
				return out, service.Revise(ctx, w.Work, id, a.Text("widget_id"), edits, display, fallback, now)
			}
			fragment := a.Text("html")
			if name == data.CreateHTMLFile {
				html, err := readFile(files, a.Text("path"))
				if err != nil {
					return nil, err
				}
				fragment = html
			}
			return out, service.Create(ctx, w.Work, id, fragment, display, fallback, now)
		})
		if name == data.CreateHTML {
			// One UTF-8 byte may take six bytes in a JSON escape.
			entry.ArgumentLimit = 6*data.MaxHTML + rttool.MaxToolArguments
		}
		add(entry)
	}
	create(data.CreateHTML, "tools/widget-create", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Card, "创建卡片", tooldata.Generic, tooldata.NoActivity)), rttool.Field{Name: "html", Kind: "string", Required: true, MaxBytes: data.MaxHTML})
	if files != nil {
		create(data.CreateHTMLFile, "tools/widget-create-from-file", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Card, "创建卡片", tooldata.Generic, tooldata.NoActivity)), rttool.Required("path"))
	}
	create(data.ReviseHTML, "tools/widget-revise", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Card, "修改卡片", tooldata.Generic, tooldata.NoActivity)), widgetID, rttool.Field{
		Name: "edits", Kind: "object_array", Required: true, Schema: map[string]any{
			"type": "array", "minItems": 1, "maxItems": widgets.MaxEdits,
			"items": map[string]any{
				"type": "object", "required": []string{"old_text", "new_text"}, "additionalProperties": false,
				"properties": map[string]any{
					"old_text": map[string]any{"type": "string", "minLength": 1},
					"new_text": map[string]any{"type": "string"},
				},
			},
		},
	})
}

func decodeEdits(raw json.RawMessage) ([]widgets.Edit, error) {
	var items []rttool.Arguments
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 || len(items) > widgets.MaxEdits {
		return nil, rttool.InputError("edits must contain 1 to 128 replacements")
	}
	fields := []rttool.Field{rttool.RequiredLiteral("old_text"), rttool.RequiredLiteral("new_text")}
	edits := make([]widgets.Edit, len(items))
	for i, item := range items {
		if _, err := rttool.ValidateArguments(fields, item); err != nil {
			return nil, err
		}
		edits[i] = widgets.Edit{OldText: item.Text("old_text"), NewText: item.Text("new_text")}
	}
	return edits, nil
}

func readHTML(service widgets.Service) assistantdata.Handler {
	return func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		offset, limit := int64(1), int64(widgets.DefaultLines)
		if a.Has("offset") {
			offset = a.Integer("offset")
		}
		if a.Has("limit") {
			limit = a.Integer("limit")
		}
		card, next, err := service.Read(ctx, w.Work, a.Text("widget_id"), offset, limit)
		if err != nil {
			return nil, err
		}
		// Avoid expanding every <, > and & in the HTML and state into JSON escapes.
		var out strings.Builder
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		err = encoder.Encode(struct {
			ID           string          `json:"widget_id"`
			DisplayText  string          `json:"display_text"`
			FallbackText string          `json:"fallback_text"`
			HTML         string          `json:"html"`
			State        json.RawMessage `json:"state"`
			StateVersion int64           `json:"state_version"`
			Offset       int64           `json:"offset"`
			NextOffset   int64           `json:"next_offset,omitempty"`
		}{card.ID, card.DisplayText, card.FallbackText, card.HTML, card.Value, card.Version, offset, next})
		return assistantdata.TextResult(strings.TrimSpace(out.String())), err
	}
}

func filePath(paths workspacefs.Paths, p string) (string, error) {
	const invalid = rttool.InputError("expected a workspace .html or .htm file outside your_files and visual_grounding")
	p, err := paths.ModelPath(p)
	if err != nil {
		return "", rttool.InputError(err.Error())
	}
	lower := strings.ToLower(p)
	if !strings.HasPrefix(p, "workspace/") || strings.HasPrefix(lower, "workspace/your_files/") ||
		strings.HasPrefix(lower, "workspace/visual_grounding/") || (path.Ext(lower) != ".html" && path.Ext(lower) != ".htm") {
		return "", invalid
	}
	return p, nil
}

func readFile(files Files, name string) (string, error) {
	p, err := filePath(files.Paths(), name)
	if err != nil {
		return "", err
	}
	f, entry, err := files.OpenFile(p)
	if err != nil {
		return "", rttool.InputError("cannot open workspace HTML file")
	}
	defer f.Close()
	if entry.Size > data.MaxHTML {
		return "", rttool.InputError("widget HTML exceeds 1 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, data.MaxHTML+1))
	if err != nil {
		return "", rttool.InputError("cannot read workspace HTML file")
	}
	return string(b), nil
}

// Recover only confirms committed effects. Never reread a changed file or
// republish a message while the executor is reconciling a lost receipt.
func Recover(ctx context.Context, store widgets.Store, w assistantdata.Invocation) (string, bool, error) {
	var args struct {
		ID  string `json:"widget_id"`
		Now bool   `json:"present_now"`
	}
	if json.Unmarshal([]byte(w.Call.Arguments), &args) != nil {
		return "", false, nil
	}
	if w.Call.Name == data.Present {
		args.Now = true
	} else {
		args.ID = w.EffectID()
	}
	found, err := store.WidgetReceipt(ctx, w.Work, args.ID, args.Now)
	if err != nil || !found {
		return "", false, err
	}
	raw, err := json.Marshal(receipt{args.ID, data.Token(args.ID), args.Now})
	return string(raw), err == nil, err
}
