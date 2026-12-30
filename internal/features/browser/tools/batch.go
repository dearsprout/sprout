package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/dom"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func (r *Tools) RegisterBrowserBatch(manager browserdata.Browser) {
	props := map[string]any{}
	for _, k := range []string{"kind", "url", "ref", "look", "within", "text", "mode", "entry", "button", "value", "key", "direction", "condition", "from_look", "from_within", "to_look", "to_within"} {
		props[k] = map[string]string{"type": "string"}
	}
	props["kind"] = map[string]any{"type": "string", "enum": []string{"navigate", "back", "forward", "reload", "click", "fill", "set_checked", "select", "press", "scroll", "hover", "wait", "drag", "hold", "mouse_down", "mouse_move", "mouse_up"}}
	for _, k := range []string{"count", "timeout_ms", "duration_ms"} {
		props[k] = map[string]string{"type": "integer"}
	}
	for _, k := range []string{"pages", "dx", "dy"} {
		props[k] = map[string]string{"type": "number"}
	}
	for key, values := range map[string][]string{"button": {"left", "middle", "right"}, "mode": {"replace", "append"}, "entry": {"typing", "paste"}, "direction": {"up", "down", "left", "right"}, "condition": {"visible", "hidden"}} {
		props[key] = map[string]any{"type": "string", "enum": values}
	}
	props["checked"] = map[string]string{"type": "boolean"}
	props["modifiers"] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"Shift", "Control", "Alt", "Meta"}}}
	fields := []rttool.Field{rttool.Required("tab"), rttool.Required("intent"), {Name: "actions", Kind: "object_array", Required: true, Schema: map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "object", "properties": props, "required": []string{"kind"}, "additionalProperties": false}}}}
	r.Add("browser.act", "tools/browser-act", tooldata.Use(tooldata.Change, tooldata.BrowserPage, tooldata.Deferred, 65*time.Second, tooldata.Show(tooldata.Act, "操作", tooldata.Generic, "browsing_web")).WithReceipt(tooldata.PageReceipt), fields, nil)
	e := r.Entries.Get("browser.act")
	e.Bind = bindBrowserTab(manager)
	e.Resolve = func(a rttool.Arguments) (assistantdata.Entry, rttool.Arguments, error) {
		if _, err := decodeSteps(a); err != nil {
			return assistantdata.Entry{}, nil, err
		}
		out := e
		out.Resolve = nil
		return out, a, nil
	}
	e.Approval = func(ctx context.Context, w workdata.Work, call rttool.Call, a rttool.Arguments) (permissions.Action, error) {
		steps, err := decodeSteps(a)
		if err != nil {
			return permissions.Action{}, err
		}
		var result permissions.Action
		run, err := manager.Get(ctx, w.SessionID, a.Text("id"))
		if err != nil {
			return result, err
		}
		for _, tab := range run.Tabs {
			if tab.ID == a.Text("tab") && !tab.Active {
				return result, rttool.InputError("select this tab with browser.manage_tabs before acting")
			}
		}
		targets := make([]dom.PreparedTarget, len(steps))
		evidence := []dom.ActionEvidence{}
		for i, s := range steps {
			args := stepArgs(a, s)
			access := stepAccess(s)
			next, err := DescribeBrowserAction(ctx, manager, access, w, call, args, r.ground(w))
			if err != nil {
				return result, err
			}
			if s.Kind == "click" && (s.Count > 1 || s.Button != "" && s.Button != "left") {
				next.Sensitive = true
			}
			if s.Kind == "press" && len(s.Modifiers) > 0 {
				next.Sensitive = true
			}
			if len(next.Targets) > 0 {
				targets[i] = next.Targets[0]
			}
			if next.ReviewContext != nil {
				evidence = append(evidence, next.ReviewContext.Actions...)
			}
			if i == 0 {
				result = next
			} else {
				if result.Origin != next.Origin {
					return result, rttool.InputError("split actions at navigation boundaries")
				}
				result.Sensitive = result.Sensitive || next.Sensitive
				result.ScreenOnly = result.ScreenOnly || next.ScreenOnly
				result.ReviewRequired = result.ReviewRequired || next.ReviewRequired
			}
		}
		result.Targets = targets
		if result.ReviewContext != nil {
			result.ReviewContext.Actions = evidence
		}
		describeBatch(&result, steps)
		bound, _ := json.Marshal(targets)
		result.Digest = sha256.Sum256(append(result.Digest[:], bound...))
		return result, nil
	}
	e.Handle = func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		steps, err := decodeSteps(a)
		if err != nil {
			return nil, err
		}
		receipts := []map[string]any{}
		var images []media.ModelImage
		var last b.Result
		outcome := toolresult.ToolCompleted
		run, err := manager.Get(ctx, w.SessionID, a.Text("id"))
		if err != nil {
			return nil, err
		}
		if run.Revision != w.Authorization.WindowRevision {
			return nil, browserToolError(b.ErrStale)
		}
		tab := a.Text("tab")
		for _, t := range run.Tabs {
			if t.ID == tab && !t.Active {
				return nil, rttool.InputError("select this tab with browser.manage_tabs before acting")
			}
		}
		for i, s := range steps {
			action := b.Action{ApprovedTarget: approvedTargetAt(w.Authorization, i), Kind: "step", Step: &s, Ground: r.ground(w.Work), ApprovedOrigin: w.Authorization.Origin, ExpectedRevision: run.Revision, DispatchID: fmt.Sprintf("%s:%d", w.EffectID(), i), OrdinaryOnly: stepAccess(s) == BrowserInput && !w.Authorization.Sensitive}
			next, actionErr := manager.Act(ctx, w.SessionID, run.ID, b.Assistant, action)
			err = actionErr
			if err != nil {
				if errors.Is(err, b.ErrOutcomeUnknown) {
					outcome = toolresult.ToolUnknown
				}
				if i == 0 {
					return nil, browserToolError(err)
				}
				receipts = append(receipts, map[string]any{"action": i, "kind": s.Kind, "status": "stopped", "error": browserToolError(err).Error(), "outcome_unknown": errors.Is(err, b.ErrOutcomeUnknown)})
				break
			}
			last = next
			receipts = append(receipts, map[string]any{"action": i, "kind": s.Kind, "status": "completed"})
			before := run.URL
			run = last.Run
			if last.Page != nil && last.Page.Screenshot != nil && r.WorkspaceFiles != nil {
				img := *last.Page.Screenshot
				img.Source = "browser"
				if ref, e := r.WorkspaceFiles.SaveModelImage(ctx, w.SessionID, img); e == nil {
					images = []media.ModelImage{ref}
				}
			}
			if i+1 < len(steps) && (before != run.URL || s.Look != "") {
				receipts = append(receipts, map[string]any{"action": i + 1, "status": "stopped", "error": "observe the new view before continuing"})
				break
			}
		}
		data, err := json.Marshal(map[string]any{"receipts": receipts, "run": last.Run, "page": last.Page, "result_id": "r" + w.EffectID(), "images": images})
		return assistantdata.ImageResult{Text: string(data), Images: images, Outcome: outcome}, err
	}
	r.Entries.Set("browser.act", e)
}

func decodeSteps(a rttool.Arguments) ([]b.Step, error) {
	var steps []b.Step
	dec := json.NewDecoder(strings.NewReader(string(a["actions"])))
	dec.DisallowUnknownFields()
	if dec.Decode(&steps) != nil || len(steps) == 0 || len(steps) > 128 {
		return nil, rttool.InputError("invalid browser actions")
	}
	var raws []map[string]json.RawMessage
	_ = json.Unmarshal(a["actions"], &raws)
	for i, s := range steps {
		for _, value := range raws[i] {
			if string(value) == "null" {
				return nil, rttool.InputError("action fields cannot be null")
			}
		}
		for _, key := range map[string][]string{"fill": {"text"}, "select": {"value"}, "set_checked": {"checked"}}[s.Kind] {
			if raws[i][key] == nil {
				return nil, rttool.InputError(s.Kind + " requires " + key)
			}
		}
	}
	for _, s := range steps {
		if !s.Valid() {
			return nil, rttool.InputError("invalid " + s.Kind + " action")
		}
		switch s.Kind {
		case "program":
			return nil, rttool.InputError("unsupported action")
		}
		if len(steps) > 1 && (s.Kind == "navigate" || s.Kind == "back" || s.Kind == "forward" || s.Kind == "reload") {
			return nil, rttool.InputError("navigation requires its own action call")
		}
	}
	return steps, nil
}

func stepAccess(s b.Step) browserAccess {
	switch s.Kind {
	case "navigate":
		return browserNavigation
	case "wait", "scroll", "hover", "back", "forward", "reload":
		return browserDocument
	default:
		return BrowserInput
	}
}

func stepArgs(a rttool.Arguments, s b.Step) rttool.Arguments {
	kind := s.Kind
	if kind == "fill" {
		kind = "type"
	}
	raw, _ := json.Marshal(s)
	return rttool.Arguments{"step": raw, "id": a["id"], "within": RawString(s.Within), "url": RawString(s.URL), "ref": RawString(s.Ref), "look": RawString(s.Look), "operation": RawString(kind)}
}
