package tools

import (
	"context"
	"errors"
	"strings"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/record"
)

const (
	deviceTool    = "browser.use_device"
	deviceEnded   = tool.InputError("手机窗口已结束。请在手机上重新开窗，再点右上角 ✓「交给助理」。")
	deviceMissing = tool.InputError("本会话找不到这个手机窗口。请用 browser.manage_windows 核对窗口 ID。")
	deviceWaiting = tool.InputError("手机窗口由用户控制。请在手机浏览器右上角点 ✓「交给助理」。")
	deviceExpired = tool.InputError("手机窗口的控制权已失效。请在手机浏览器右上角重新点 ✓「交给助理」。")
	deviceOffline = tool.InputError("手机浏览器已离线。请把应用切回前台，打开原窗口，再点右上角 ✓「交给助理」。")
	deviceChanged = tool.InputError("手机页面或控制权已变化。请用 browser.use_device 的 observe 重新查看。")
	deviceBusy    = tool.InputError("手机窗口正在操作中。请稍后再查看。")
)

func deviceOperation(a tool.Arguments) (string, tool.Arguments, error) {
	kind := a.Text("action")
	switch kind {
	case "observe":
		if a.Has("url") || a.Has("ref") || a.Has("text") {
			return "", nil, tool.InputError("observe 只接受可选的 task_id。")
		}
	case "navigate":
		if network.Origin(a.Text("url")) == "" || a.Has("ref") || a.Has("text") {
			return "", nil, tool.InputError("navigate 需要同站的 http(s) 网址 url，不接受 ref 或 text。")
		}
	case "click", "type":
		if a.Text("ref") == "" || a.Has("url") || (kind == "click" && a.Has("text")) || (kind == "type" && a.Text("text") == "") {
			return "", nil, tool.InputError("click 需要 ref，type 需要 ref 和 text。请使用最近一次查看返回的控件。")
		}
	default:
		return "", nil, tool.InputError("手机窗口仅支持 observe、navigate、click 和 type。")
	}
	delete(a, "action")
	return kind, a, nil
}

func openDeviceWindow(run b.Snapshot) bool {
	return run.Runtime == "device" && (run.Status == b.Ready || run.Status == b.Running || run.Status == b.Starting || run.Status == b.WaitingForUser)
}

func deviceWindowError(run b.Snapshot) error {
	switch {
	case run.Runtime != "device":
		return deviceMissing
	case !openDeviceWindow(run):
		return deviceEnded
	case run.Status == b.Running || run.Status == b.Starting:
		return deviceBusy
	case run.Availability == "offline":
		return deviceOffline
	case run.DeviceLease == "expired":
		return deviceExpired
	case run.DeviceLease != "active" || run.Controller != b.Assistant:
		return deviceWaiting
	}
	return nil
}

// Resolve only within this chat. A window can outlive the work that opened it.
func bindDeviceWindow(manager browserdata.Browser) func(context.Context, workdata.Work, tool.Arguments) (tool.Arguments, error) {
	return func(ctx context.Context, w workdata.Work, a tool.Arguments) (tool.Arguments, error) {
		var run b.Snapshot
		if id := a.Text("task_id"); id != "" {
			var err error
			run, err = manager.Get(ctx, w.SessionID, id)
			if errors.Is(err, record.ErrNotFound) {
				return nil, deviceMissing
			}
			if err != nil {
				return nil, err
			}
		} else {
			list, err := manager.List(ctx, w.SessionID)
			if err != nil {
				return nil, err
			}
			var options []string
			ended := false
			for _, candidate := range list.Runs {
				if !openDeviceWindow(candidate) {
					ended = ended || candidate.Runtime == "device"
					continue
				}
				run = candidate
				options = append(options, run.ID+"（"+run.Availability+"，"+run.DeviceLease+"）")
			}
			if len(options) == 0 {
				if ended {
					return nil, deviceEnded
				}
				return nil, tool.InputError("本会话没有打开的手机窗口。请先在手机上打开网页，再点右上角 ✓「交给助理」。")
			}
			if len(options) > 1 {
				return nil, tool.InputError("本会话有多个手机窗口，请指定 task_id。可选窗口有 " + strings.Join(options, "、") + "。")
			}
		}
		if err := deviceWindowError(run); err != nil {
			return nil, err
		}
		if a.Text("operation") == "navigate" && network.Origin(a.Text("url")) != network.Origin(run.URL) {
			return nil, tool.InputError("手机窗口只能在已授权的网站内跳转。请在手机上打开目标网站，再点右上角 ✓「交给助理」。")
		}
		a["id"] = RawString(run.ID)
		return a, nil
	}
}

func deviceToolError(err error) error {
	switch {
	case errors.Is(err, b.ErrOutcomeUnknown):
		return errors.Join(tool.InputError("手机操作结果未知。请先在手机上核对，不要重复操作。"), err)
	case errors.Is(err, b.ErrDeviceOffline):
		return deviceOffline
	case errors.Is(err, b.ErrControl):
		return deviceExpired
	case errors.Is(err, b.ErrStale):
		return deviceChanged
	case errors.Is(err, b.ErrBusy):
		return deviceBusy
	case errors.Is(err, b.ErrUnavailable), errors.Is(err, b.ErrWindowEnded):
		return deviceEnded
	case errors.Is(err, b.ErrBlocked):
		return tool.InputError("手机未允许这次操作。请在手机上检查当前网站和控件。")
	}
	return browserToolError(err)
}
