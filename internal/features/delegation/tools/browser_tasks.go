package tools

import (
	"context"
	"encoding/json"
	"strings"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var (
	browserBrowseFields = []rttool.Field{multiagent.TitleField(), rttool.Required("task_id"), rttool.Required("task"), rttool.Optional("url"), rttool.Optional("tab"), rttool.Optional("profile"), rttool.Optional("account_hint")}
	webResearchFields   = []rttool.Field{multiagent.TitleField(), rttool.Required("mission"), rttool.Optional("slug")}
)

func (r *Tools) RegisterSpecializedTasks(manager browserdata.Browser) {
	if r.Search != nil && r.PublicReader != nil {
		if _, search := r.Entries.Lookup("browser.search"); search {
			r.Add(delegationdata.WebResearch, "tools/browser-research", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Dispatch, "安排深入研究", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.BrowserSummary),
				webResearchFields, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
					mission, err := researchMission(a)
					if err != nil {
						return nil, err
					}
					return r.submitSpecialized(ctx, w, a.Text("title"), mission, workdata.DelegationPublicResearch, "")
				})
			entry := r.Entries.Get(delegationdata.WebResearch)
			entry.Validate = multiagent.TaskArguments
			entry.Allowed = r.Entries.Get("browser.search").Allowed
			r.Entries.Set(delegationdata.WebResearch, entry)
		}
	}
	if manager == nil || !manager.Available() {
		return
	}
	r.Add(delegationdata.BrowserBrowse, "tools/browser-browse", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Dispatch, "安排网页浏览", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.BrowserSummary),
		browserBrowseFields, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			if p := a.Text("profile"); p != "" && (p != "default" || a.Text("task_id") != "new") {
				return nil, rttool.InputError("profile must be a listed profile and is only valid for new work")
			}
			if a.Text("task_id") == "new" && a.Text("tab") != "" {
				return nil, rttool.InputError("tab requires an existing window")
			}
			// A starting destination is a navigation proposal, not a cited source.
			// The browser worker still obtains site authorization before opening it.
			if address := a.Text("url"); address != "" && permissions.Origin(address) == "" {
				return nil, rttool.InputError("url must be a valid http/https browser destination without credentials")
			}
			windowID := a.Text("task_id")
			if windowID == "new" {
				windowID = ""
			} else {
				window, err := manager.Get(ctx, w.SessionID, windowID)
				if err != nil {
					return nil, err
				}
				if tab := a.Text("tab"); tab != "" {
					found := false
					for _, t := range window.Tabs {
						if t.ID == tab {
							found = true
						}
					}
					if !found {
						return nil, rttool.InputError("tab does not belong to the requested window")
					}
				}
				if window.Runtime == "device" || (window.Status != browsercontract.Ready && window.Status != browsercontract.WaitingForUser) || window.Controller != browsercontract.Assistant {
					return nil, rttool.InputError("the browser window cannot be continued")
				}
				if window.WorkID != "" && window.WorkID != w.ID {
					switch window.WorkStatus {
					case "completed", "failed":
					case "cancelled", "interrupted":
						return nil, rttool.InputError("the browser task has stopped")
					default:
						store, ok := r.Store.(interface {
							SendBrowserInput(context.Context, workdata.Work, string, string, string, delegationdata.InputPolicy) (workdata.Work, error)
						})
						if !ok {
							return nil, recorderr.ErrInvalid
						}
						return store.SendBrowserInput(ctx, w.Work, windowID, w.EffectID(), browserInput(a), delegation.BrowserInputPolicy())
					}
				}
			}
			w.BrowserContext = browserOptions(a)
			submit := func() (workdata.Work, error) {
				return r.submitSpecialized(ctx, w, a.Text("title"), a.Text("task"), workdata.DelegationBrowser, windowID)
			}
			if windowID == "" {
				return submit()
			}
			var child workdata.Work
			err := manager.Reassign(ctx, w.SessionID, windowID, w.EffectID(), func() error {
				var err error
				child, err = submit()
				return err
			})
			return child, err
		})
	entry := r.Entries.Get(delegationdata.BrowserBrowse)
	entry.Validate = multiagent.TaskArguments
	r.Entries.Set(delegationdata.BrowserBrowse, entry)
}

func (r *Tools) submitSpecialized(ctx context.Context, w assistantdata.Invocation, title, task, role, window string) (workdata.Work, error) {
	if strings.TrimSpace(task) == "" {
		return workdata.Work{}, rttool.InputError("provide a concrete task")
	}
	if w.Kind != workdata.KindChat || w.Scheduled || w.DelegationContinuation {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	return r.coordinator().Spawn(ctx, w.Work, workdata.Submission{
		ID: w.EffectID(), SessionID: w.SessionID, Kind: workdata.KindSubagent,
		ParentID: w.ID, DelegationTitle: strings.TrimSpace(title), Text: task, Model: w.Model, DelegationRole: role, BrowserBinding: workdata.BrowserBinding{BrowserWindowID: window, BrowserContext: w.BrowserContext},
	})
}

func researchMission(a rttool.Arguments) (string, error) {
	mission := a.Text("mission")
	if slug := a.Text("slug"); slug != "" {
		if len(slug) > 100 || strings.ContainsAny(slug, "/\\\r\n\x00") {
			return "", rttool.InputError("invalid research slug")
		}
		data, _ := json.Marshal(map[string]string{"slug": slug})
		mission += "\n\n" + string(data)
	}
	return mission, nil
}

func browserOptions(a rttool.Arguments) string {
	contextData := map[string]string{}
	for _, key := range []string{"url", "tab", "profile", "account_hint"} {
		if v := a.Text(key); v != "" {
			contextData[key] = v
		}
	}
	if len(contextData) > 0 {
		raw, _ := json.Marshal(contextData)
		return string(raw)
	}
	return ""
}

// A live window keeps its original assignment and title. Only the private
// instruction and navigation options are appended, including on replay.
func browserInput(a rttool.Arguments) string {
	task := a.Text("task")
	if options := browserOptions(a); options != "" {
		task += "\n\n" + options
	}
	return task
}
