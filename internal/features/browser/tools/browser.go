package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/dom"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type browserAccess int

const (
	browserManagement browserAccess = iota + 1
	browserNewWindow
	browserNavigation
	browserDocument
	BrowserInput
	browserTabSwitch
)

func checkDeviceBrowser(manager browserdata.Browser, work workdata.Work) error {
	if !work.InteractiveChat() {
		return rttool.InputError("只有前台聊天或通话可以打开手机窗口，浏览专员只能使用 cloud。")
	}
	if work.InstallationID == "" {
		return rttool.InputError("这条消息没有已验证的手机身份，请从手机应用发起。")
	}
	if !manager.DeviceAvailable(work.InstallationID) {
		return browserToolError(browsercontract.ErrDeviceOffline)
	}
	return nil
}

func DescribeBrowserAction(ctx context.Context, manager browserdata.Browser, access browserAccess, work workdata.Work, call rttool.Call, args rttool.Arguments, ground browsercontract.Grounder) (permissions.Action, error) {
	action := permissions.Action{Name: call.Name, WindowID: args.Text("id"), Navigation: access == browserNewWindow || access == browserNavigation || access == browserTabSwitch}
	address := args.Text("url")
	label := "访问网站"
	switch access {
	case browserNewWindow:
		switch args.Text("runtime") {
		case "", "cloud":
			if !manager.Available() {
				return action, errors.Join(permissions.ErrTargetUnavailable, browsercontract.UnavailableError(manager))
			}
		case "device":
			if err := checkDeviceBrowser(manager, work); err != nil {
				return action, err
			}
		default:
			return action, permissions.ErrTargetUnavailable
		}
		action.WindowID = (assistantdata.Invocation{Work: work, Call: call}).EffectID()
	case browserNavigation, browserDocument, BrowserInput, browserTabSwitch:
		run, err := manager.Get(ctx, work.SessionID, action.WindowID)
		if errors.Is(err, recorderr.ErrNotFound) {
			return action, permissions.ErrTargetUnavailable
		}
		if err != nil {
			return action, err
		}
		if call.Name == deviceTool {
			if err := deviceWindowError(run); err != nil {
				return action, err
			}
		} else if run.Runtime == "device" {
			return action, permissions.ErrTargetUnavailable
		}
		if !browserWindowAllowed(work, run) {
			return action, permissions.ErrTargetUnavailable
		}
		if run.Status != browsercontract.Ready || run.Controller != browsercontract.Assistant {
			return action, permissions.ErrTargetUnavailable
		}
		action.WindowRevision = run.Revision
		if access == browserTabSwitch || (access != browserNavigation && args.Text("tabId") != "") {
			found := false
			for _, tab := range run.Tabs {
				if tab.ID == args.Text("tabId") {
					address = tab.URL
					found = true
					break
				}
			}
			if !found {
				return action, rttool.InputError("tab is stale; observe the browser window again")
			}
		} else if access != browserNavigation {
			address = run.URL
		}
		action.Observe = access == browserDocument
		action.Sensitive = access == BrowserInput
		action.ScreenOnly = action.Sensitive
		action.ReviewContext = &permissions.WebsiteContext{PageURL: ReviewURL(run.URL), PageTitle: run.Title, TargetURL: ReviewURL(address)}
		inspectable := args.Text("operation") == "click" || args.Text("operation") == "type" || args.Text("operation") == "select" || args.Text("operation") == "set_checked" || args.Text("operation") == "press"
		if access == BrowserInput && inspectable && run.Runtime == "cloud" && (args.Text("ref") != "" || args.Text("look") != "") {
			if checker, ok := manager.(interface {
				InspectAction(context.Context, string, string, browsercontract.Action) (dom.PreparedTarget, error)
			}); ok {
				var step *browsercontract.Step
				if raw := args["step"]; len(raw) > 0 {
					if err := json.Unmarshal(raw, &step); err != nil {
						return action, err
					}
				}
				target, err := checker.InspectAction(telemetry.With(ctx, "work_id", work.ID, "call_id", call.ID, "window_id", action.WindowID), work.SessionID, action.WindowID, browsercontract.Action{Kind: args.Text("operation"), Ref: args.Text("ref"), Look: args.Text("look"), Within: args.Text("within"), Ground: ground, Step: step})
				if err != nil {
					return action, browserToolError(err)
				}
				action.Targets = []dom.PreparedTarget{target}
				action.Sensitive = target.Evidence.Classification != "ordinary" && target.Evidence.Classification != "review"
				action.ReviewRequired = target.Evidence.Classification == "review"
				action.ReviewContext.PageURL, action.ReviewContext.PageTitle = ReviewURL(target.PageURL), target.PageTitle
				evidence := target.Evidence
				evidence.Href, evidence.FormAction = ReviewURL(evidence.Href), ReviewURL(evidence.FormAction)
				action.ReviewContext.Actions = []dom.ActionEvidence{evidence}
				action.ScreenOnly = screenTarget(target, evidence)
				if action.ScreenOnly {
					action.Sensitive = true
				}
			}
		}
		if access == BrowserInput {
			telemetry.Logger(ctx).InfoContext(ctx, "browser action authorization route", "work_id", work.ID, "call_id", call.ID, "window_id", action.WindowID, "operation", args.Text("operation"), "ref", args.Text("ref"), "has_look", args.Text("look") != "", "runtime", run.Runtime, "sensitive", action.Sensitive, "model_review_required", action.ReviewRequired)
		}
		if action.Sensitive {
			label = "操作网页"
		}
	default:
		return action, permissions.ErrTargetUnavailable
	}
	action.Origin = permissions.Origin(address)
	if action.Origin == "" || action.WindowID == "" {
		return action, permissions.ErrTargetUnavailable
	}
	if action.ReviewContext == nil {
		action.ReviewContext = &permissions.WebsiteContext{}
	}
	if action.Navigation {
		action.ReviewContext.TargetURL = ReviewURL(address)
		AddObservedNavigationContext(ctx, address, action.ReviewContext)
	}
	action.Summary = label + " " + action.Origin
	identity := strings.Join([]string{call.Name, action.Origin, action.WindowID,
		strconv.FormatInt(action.WindowRevision, 10), call.Arguments}, "\x00")
	if access == BrowserInput && !action.Sensitive {
		identity += "\x00ordinary_input"
	}
	targetIdentity, _ := json.Marshal(action.Targets)
	action.Digest = sha256.Sum256([]byte(identity + "\x00" + string(targetIdentity)))
	for token := range strings.FieldsSeq(work.Text) {
		if work.DelegationRole == "" && permissions.Origin(strings.Trim(token, `"'()<>，。；、`)) == action.Origin {
			action.UserNamedSite = true
			break
		}
	}
	return action, nil
}

func browserWindowAllowed(work workdata.Work, run browsercontract.Snapshot) bool {
	return work.DelegationRole != workdata.DelegationBrowser ||
		run.Runtime == "cloud" && run.WorkID == work.ID
}

func (r *Tools) RegisterBrowser(manager browserdata.Browser) {
	operations := map[string]assistantdata.Entry{}
	add := func(name, promptID string, access browserAccess, effect bool, fields []rttool.Field, handle assistantdata.Handler) {
		e := assistantdata.Entry{Spec: rttool.Specification(name, fields), PromptID: promptID, Fields: fields, Handle: handle}
		if effect {
			e.Mode = tooldata.Change
		} else {
			e.Mode = tooldata.Serial
		}
		if access != browserManagement {
			e.Approval = func(ctx context.Context, work workdata.Work, call rttool.Call, args rttool.Arguments) (permissions.Action, error) {
				return DescribeBrowserAction(ctx, manager, access, work, call, args, r.ground(work))
			}
		}

		operations[name] = e
	}
	add("open", "browser/window-open", browserNewWindow, true,
		[]rttool.Field{rttool.Required("url"), rttool.Optional("title"), rttool.Optional("runtime")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			if a.Text("runtime") == "device" {
				if err := checkDeviceBrowser(manager, w.Work); err != nil {
					return nil, err
				}
				result, err := manager.OpenDeviceForWork(ctx, w.SessionID, w.ID, w.EffectID(), w.InstallationID,
					a.Text("title"), a.Text("url"), w.Authorization.Origin)
				if err == nil && result.Run.DeviceLease == "awaiting_user" {
					result.Notice = "手机窗口已创建，等待用户点开聊天卡片。"
				}
				return r.BrowserImageResult(ctx, w.Work, result, err)
			}
			result, err := manager.OpenApproved(ctx, w.SessionID, w.ID, w.EffectID(), a.Text("title"), a.Text("url"), w.Authorization.Origin)
			if w.DelegationRole != workdata.DelegationBrowser {
				result.Page = nil
			}
			var navigation *browsercontract.NavigationApproval
			if errors.As(err, &navigation) {
				return nil, rttool.InputError("window_id=" + result.Run.ID + "; " + browserToolError(err).Error())
			}
			return r.BrowserImageResult(ctx, w.Work, result, err)
		})
	add("list", "browser/window-list", browserManagement, false, nil,
		func(ctx context.Context, w assistantdata.Invocation, _ rttool.Arguments) (any, error) {
			list, err := manager.List(ctx, w.SessionID)
			if err != nil {
				return nil, err
			}
			windows := []map[string]any{}
			for _, run := range list.Runs {
				if openDeviceWindow(run) {
					windows = append(windows, map[string]any{
						"task_id": run.ID, "runtime": run.Runtime, "status": run.Status, "control_owner": run.Controller,
						"work_id": run.WorkID, "work_status": run.WorkStatus, "device_lease": run.DeviceLease, "availability": run.Availability,
					})
					continue
				}
				if run.Status != browsercontract.Ready && run.Status != browsercontract.Starting && run.Status != browsercontract.WaitingForUser {
					continue
				}
				window := map[string]any{"task_id": run.ID, "runtime": run.Runtime, "status": run.Status, "control_owner": run.Controller, "title": run.Title, "url": run.URL, "work_id": run.WorkID, "work_status": run.WorkStatus, "tabs": run.Tabs}
				if run.Runtime == "cloud" {
					window["profile"] = "default"
				}
				windows = append(windows, window)
			}
			return map[string]any{"profiles": []map[string]string{{"id": "default", "label": "Default"}}, "windows": windows}, nil
		})

	action := func(kind, promptID string, access browserAccess, effect bool, fields ...rttool.Field) {
		add(kind, promptID, access, effect, append([]rttool.Field{rttool.Required("id")}, fields...),
			func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
				// Binding runs again after approval. An implicit selection must
				// never transfer that approval to another window.
				if w.Call.Name == deviceTool && (a.Text("id") != w.Authorization.WindowID || w.Authorization.WindowRevision <= 0) {
					return nil, deviceChanged
				}
				if w.DelegationRole != workdata.DelegationBrowser && (kind == "tab_new" || kind == "tab_switch" || kind == "tab_close") {
					run, err := manager.Get(ctx, w.SessionID, a.Text("id"))
					if err != nil {
						return nil, err
					}
					if run.WorkID != "" && run.WorkID != w.ID && !terminalBrowserWork(run.WorkStatus) {
						return nil, rttool.InputError("browser task is working; send instructions with browser.browse")
					}
				}
				if w.DelegationRole == workdata.DelegationBrowser {
					run, err := manager.Get(ctx, w.SessionID, a.Text("id"))
					if err != nil || !browserWindowAllowed(w.Work, run) {
						return nil, permissions.ErrTargetUnavailable
					}
				}
				if kind == "observe" && a.Text("tabId") != "" {
					current, err := manager.Get(ctx, w.SessionID, a.Text("id"))
					if err != nil {
						return nil, err
					}
					for _, tab := range current.Tabs {
						if tab.ID == a.Text("tabId") && !tab.Active {
							selected, err := manager.Act(ctx, w.SessionID, current.ID, browsercontract.Assistant, browsercontract.Action{Kind: "tab_switch", TabID: tab.ID, ApprovedOrigin: w.Authorization.Origin, ExpectedRevision: w.Authorization.WindowRevision})
							if err != nil {
								return nil, browserToolError(err)
							}
							w.Authorization.WindowRevision = selected.Run.Revision
						}
					}
				}
				var observation *browsercontract.Observation
				if kind == "observe" && w.Call.Name != deviceTool {
					var fields []string
					_ = json.Unmarshal(a["fields"], &fields)
					observation = &browsercontract.Observation{View: a.Text("view"), Query: a.Text("query"), Ref: a.Text("ref"), Fields: fields}
					if !observation.Valid() {
						return nil, rttool.InputError("invalid observation")
					}
				}
				result, err := manager.Act(ctx, w.SessionID, a.Text("id"), browsercontract.Assistant, browsercontract.Action{
					ApprovedTarget: approvedTargetAt(w.Authorization, 0), Observation: observation, Look: a.Text("look"), Within: a.Text("within"), Ground: r.ground(w.Work),
					Kind: kind, TabID: actionTabID(kind, a), URL: a.Text("url"), Ref: actionRef(kind, a), LinkRef: linkRef(kind, a), Text: a.Text("text"),
					ApprovedOrigin: w.Authorization.Origin, ExpectedRevision: w.Authorization.WindowRevision,
					DispatchID: w.EffectID(), OrdinaryOnly: access == BrowserInput && !w.Authorization.Sensitive,
				})
				if w.Call.Name == deviceTool && err != nil {
					return nil, deviceToolError(err)
				}
				// A confirmed ordinary search emitted this exact GET navigation.
				// Loading awaits consent; the search input itself is no longer
				// ambiguous. Sensitive actions retain outcome_unknown.
				var navigation *browsercontract.NavigationApproval
				if access == BrowserInput && !w.Authorization.Sensitive && errors.As(err, &navigation) {
					err = navigation
				}
				if err == nil && kind == "close" && result.Run.WorkID != "" && result.Run.WorkID != w.ID && !terminalBrowserWork(result.Run.WorkStatus) && r.Conversation != nil {
					if cancelErr := r.Conversation.CancelWork(ctx, result.Run.WorkID); cancelErr != nil {
						return nil, errors.Join(browsercontract.ErrOutcomeUnknown, cancelErr)
					}
				}
				if access == browserManagement {
					result.Run.URL, result.Run.Title = "", ""
					result.Run.Tabs = nil
				}
				for i := range result.Run.Tabs {
					tab := &result.Run.Tabs[i]
					if permissions.Origin(tab.URL) != w.Authorization.Origin {
						tab.URL = permissions.Origin(tab.URL)
						tab.Title = ""
					}
				}
				if kind == "observe" && a["image"] != nil && err == nil && result.Page != nil && result.Page.Screenshot != nil {
					request, e := DecodeImageInspection(a["image"])
					if e != nil {
						return nil, e
					}
					return r.renderBrowserInspection(ctx, w, request, *result.Page.Screenshot, &result)
				}
				return r.BrowserImageResult(ctx, w.Work, result, err)
			})
	}
	add("tabs_list", "tools/browser-manage-tabs", browserManagement, false, nil, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		return manager.Get(ctx, w.SessionID, a.Text("id"))
	})
	action("observe", "tools/browser-observe", browserDocument, false)
	action("navigate", "browser/navigate", browserNavigation, true, rttool.Required("url"))
	action("tab_new", "browser/tab-new", browserNavigation, true, rttool.Required("url"))
	action("tab_switch", "browser/tab-switch", browserTabSwitch, false, rttool.Required("tabId"))
	action("tab_close", "browser/tab-close", browserDocument, true, rttool.Required("tabId"))
	action("click", "", BrowserInput, true, rttool.Optional("ref"), rttool.Optional("look"), rttool.Optional("within"))
	action("type", "", BrowserInput, true, rttool.Optional("ref"), rttool.Optional("look"), rttool.Optional("within"), rttool.Required("text"))
	action("close", "browser/window-close", browserManagement, true)
	r.RegisterBrowserGroups(manager, operations)
}

func actionTabID(kind string, a rttool.Arguments) string {
	if kind == "tab_switch" || kind == "tab_close" {
		return a.Text("tabId")
	}
	return ""
}

func actionRef(kind string, a rttool.Arguments) string {
	if kind == "tab_new" || kind == "observe" {
		return ""
	}
	return a.Text("ref")
}

func linkRef(kind string, a rttool.Arguments) string {
	if kind == "tab_new" {
		return a.Text("ref")
	}
	return ""
}

func terminalBrowserWork(status string) bool {
	switch status {
	case "completed", "done", "failed", "cancelled", "interrupted":
		return true
	}
	return false
}
