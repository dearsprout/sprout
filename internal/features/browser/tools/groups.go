package tools

import (
	"context"
	"encoding/json"

	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func RawString(s string) json.RawMessage { v, _ := json.Marshal(s); return v }

func enumField(name string, required bool, values ...string) rttool.Field {
	return rttool.Field{Name: name, Kind: "string", Required: required, Schema: map[string]any{"type": "string", "enum": values}}
}

// A tab identifier is resolved only inside the task's session and assigned
// window. It is never a global CDP target lookup.
func bindBrowserTab(manager browserdata.Browser) func(context.Context, workdata.Work, rttool.Arguments) (rttool.Arguments, error) {
	return func(ctx context.Context, w workdata.Work, a rttool.Arguments) (rttool.Arguments, error) {
		list, err := manager.List(ctx, w.SessionID)
		if err != nil {
			return nil, err
		}
		for _, run := range list.Runs {
			if w.DelegationRole != workdata.DelegationBrowser || run.WorkID != w.ID || run.Runtime == "device" {
				continue
			}
			if id := a.Text("id"); id != "" && id != run.ID {
				continue
			}
			if tab := a.Text("tab"); tab != "" {
				found := false
				for _, t := range run.Tabs {
					if t.ID == tab {
						found = true
						break
					}
				}
				if !found {
					continue
				}
				a["tabId"] = a["tab"]
			}
			if a.Text("ref") != "" && a.Text("operation") == "tab_new" {
				href := observedLink(ctx, a.Text("ref"))
				if href == "" {
					return nil, rttool.InputError("link reference is not from an observed view")
				}
				if a.Text("url") != "" {
					return nil, rttool.InputError("open accepts url or ref, not both")
				}
				a["url"] = RawString(href)
			}
			a["id"] = RawString(run.ID)
			return a, nil
		}
		return nil, rttool.InputError("tab is absent from this browser task; read browser.manage_tabs first")
	}
}

func (r *Tools) RegisterBrowserGroups(manager browserdata.Browser, operations map[string]assistantdata.Entry) {
	put := func(name, promptID string, policy tooldata.Policy, fields []rttool.Field, choose func(rttool.Arguments) (string, rttool.Arguments, error)) {
		policy.Receipt = tooldata.PageReceipt
		group := assistantdata.MakeEntry(name, promptID, policy, fields, nil)
		if name == deviceTool {
			group.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() && !w.Background }
		}
		group.Resolve = func(a rttool.Arguments) (assistantdata.Entry, rttool.Arguments, error) {
			kind, args, err := choose(a)
			if err != nil {
				return assistantdata.Entry{}, nil, err
			}
			op, ok := operations[kind]
			if !ok {
				return assistantdata.Entry{}, nil, rttool.InputError("unsupported browser operation")
			}
			op.Spec.Name = name
			mode := op.Mode
			op.Policy = policy
			op.Mode = mode
			if kind == "observe" && args["image"] != nil {
				inspection, err := DecodeImageInspection(args["image"])
				if err != nil {
					return assistantdata.Entry{}, nil, err
				}
				if inspection.Source != nil {
					op.Approval = nil
					op.Handle = r.InspectBrowserImage
				}
			}

			if (kind == "open" || kind == "tab_new") && args.Text("url") == "about:blank" {
				op.Approval = nil
			}
			switch name {
			case deviceTool:
				op.Bind = bindDeviceWindow(manager)
				op.Allowed = group.Allowed
			case "browser.observe", "browser.manage_tabs":
				op.Bind = bindBrowserTab(manager)
			}
			if kind == "list" {
				op.Allowed = func(w workdata.Work) bool { return w.DelegationRole != workdata.DelegationBrowser }
			}
			if kind == "open" {
				op.Allowed = func(w workdata.Work) bool {
					return w.DelegationRole != workdata.DelegationBrowser || w.BrowserWindowID == ""
				}
			}
			args["operation"] = RawString(kind)
			return op, args, nil
		}
		r.Entries.Set(name, group)
	}
	runtime := enumField("runtime", false, "cloud", "device")
	runtime.Schema["description"] = "仅用于 open 新窗口，不带 task_id。默认 cloud。device 仅限前台会话，用发来消息或通话的在线手机打开应用内浏览器，需要 http(s) 网址，不能带 profile。浏览专员只能用 cloud。"
	put("browser.manage_windows", "tools/browser-manage-windows", tooldata.Use(tooldata.Change, tooldata.BrowserWindow, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看浏览器窗口", tooldata.Generic, "browsing_web")), []rttool.Field{enumField("action", true, "list", "open", "close"), runtime, rttool.Optional("task_id"), rttool.Optional("tab"), rttool.Optional("url"), rttool.Optional("profile"), rttool.Optional("cursor")}, func(a rttool.Arguments) (string, rttool.Arguments, error) {
		kind := a.Text("action")
		if kind != "list" && kind != "open" && kind != "close" {
			return "", nil, rttool.InputError("unsupported window action")
		}
		if _, provided := a["runtime"]; provided {
			if kind != "open" || a["task_id"] != nil {
				return "", nil, rttool.InputError("runtime 仅用于 open 新窗口，不能带 task_id。")
			}
			switch a.Text("runtime") {
			case "cloud":
			case "device":
				if a["profile"] != nil {
					return "", nil, rttool.InputError("手机应用内浏览器不接受 profile。")
				}
				if network.Origin(a.Text("url")) == "" {
					return "", nil, rttool.InputError("手机应用内浏览器需要有效的 http 或 https 网址。")
				}
			default:
				return "", nil, rttool.InputError("runtime 只能是 cloud 或 device。")
			}
		}
		if p := a.Text("profile"); p != "" && p != "default" {
			return "", nil, rttool.InputError("profile not found")
		}
		if a.Text("cursor") != "" {
			return "", nil, rttool.InputError("cursor is not from the current window listing")
		}
		if id := a.Text("task_id"); id != "" {
			a["id"] = RawString(id)
			if a.Text("tab") != "" {
				a["tabId"] = a["tab"]
			}
			if kind == "open" {
				kind = "tab_new"
			} else if kind == "close" && a.Text("tab") != "" {
				kind = "tab_close"
			}
		}
		if kind == "close" && a.Text("id") == "" {
			return "", nil, rttool.InputError("close requires task_id")
		}
		if kind == "open" || kind == "tab_new" {
			if a.Text("url") == "" {
				a["url"] = RawString("about:blank")
			}
		}
		delete(a, "action")
		delete(a, "task_id")
		delete(a, "profile")
		delete(a, "cursor")
		delete(a, "tab")
		return kind, a, nil
	})
	put(deviceTool, "tools/browser-use-device", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "操作手机浏览器", tooldata.Generic, "browsing_web")), []rttool.Field{
		enumField("action", true, "observe", "navigate", "click", "type"), rttool.Optional("task_id"),
		rttool.Optional("url"), rttool.Optional("ref"), rttool.Optional("text"),
	}, deviceOperation)
	put("browser.manage_tabs", "tools/browser-manage-tabs", tooldata.Use(tooldata.Change, tooldata.BrowserPage, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Tabs, "查看浏览器标签页", tooldata.Generic, "browsing_web")), []rttool.Field{enumField("kind", true, "list", "open", "select", "close"), rttool.Optional("url"), rttool.Optional("tab"), rttool.Optional("ref")}, func(a rttool.Arguments) (string, rttool.Arguments, error) {
		kind := a.Text("kind")
		delete(a, "kind")
		switch kind {
		case "list":
			kind = "tabs_list"
		case "open":
			kind = "tab_new"
			if a.Text("url") == "" && a.Text("ref") == "" {
				a["url"] = RawString("about:blank")
			}
		case "select":
			kind = "tab_switch"
		case "close":
			kind = "tab_close"
		default:
			return "", nil, rttool.InputError("unsupported tab operation")
		}
		if (kind == "tab_switch" || kind == "tab_close" || a.Text("ref") != "") && a.Text("tab") == "" {
			return "", nil, rttool.InputError("this operation requires tab")
		}
		return kind, a, nil
	})
	put("browser.observe", "tools/browser-observe", tooldata.Use(tooldata.Change, tooldata.BrowserPage, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看网页内容", tooldata.Generic, "browsing_web")), []rttool.Field{rttool.Required("tab"), enumField("view", false, "auto", "text", "element"), rttool.Optional("query"), rttool.Optional("ref"), {Name: "fields", Kind: "string_array"}, {Name: "image", Kind: "object", Schema: browserImageSchema()}}, func(a rttool.Arguments) (string, rttool.Arguments, error) { return "observe", a, nil })
	r.RegisterBrowserBatch(manager)
}

func observedLink(ctx context.Context, ref string) string {
	messages, _ := ctx.Value(assistantdata.TranscriptKey{}).([]runagent.Item)
	var find func(any) string
	find = func(v any) string {
		switch x := v.(type) {
		case map[string]any:
			if x["ref"] == ref {
				if href, ok := x["href"].(string); ok {
					return href
				}
			}
			for _, v := range x {
				if href := find(v); href != "" {
					return href
				}
			}
		case []any:
			for _, v := range x {
				if href := find(v); href != "" {
					return href
				}
			}
		}
		return ""
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != "tool" || m.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		var data any
		if json.Unmarshal([]byte(m.Text()), &data) == nil {
			if href := find(data); href != "" {
				return href
			}
		}
	}
	return ""
}
