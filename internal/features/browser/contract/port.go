package contract

import (
	"context"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

// Browser is the set of browser operations available to product tool handlers.
// The caller supplies its implementation; handlers never create a Manager.
type Browser interface {
	Available() bool
	DeviceAvailable(string) bool
	Get(context.Context, string, string) (browsercontract.Snapshot, error)
	List(context.Context, string) (browsercontract.List, error)
	OpenApproved(context.Context, string, string, string, string, string, string) (browsercontract.Result, error)
	OpenDeviceForWork(context.Context, string, string, string, string, string, string, string) (browsercontract.Result, error)
	Reassign(context.Context, string, string, string, func() error) error
	Act(context.Context, string, string, browsercontract.Controller, browsercontract.Action) (browsercontract.Result, error)
}

// IsPageTool identifies the host tools that return browser receipts.
func IsPageTool(name string) bool {
	switch name {
	case "browser.use_device", "browser.manage_windows", "browser.manage_tabs", "browser.observe", "browser.act":
		return true
	}
	return false
}
