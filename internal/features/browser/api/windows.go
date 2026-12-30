package api

import (
	context "context"
	capability "github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	device "github.com/dearsprout/sprout/internal/capabilities/browser/device"
)

type Windows interface {
	Act(ctx context.Context, session, id string, operator browsercontract.Controller, action browsercontract.Action) (result browsercontract.Result, resultErr error)
	Preview(ctx context.Context, session, id, viewer string) (browsercontract.Preview, error)
	CookieStatus() capability.CookieStatus
	ClearCookies(ctx context.Context) error
	OpenDevice(ctx context.Context, session, id, installation string) (browsercontract.Result, bool, error)
	GrantDeviceControl(ctx context.Context, conn *device.Connection, scope device.Scope, origin string) (device.Lease, error)
	RevokeDeviceControl(ctx context.Context, conn *device.Connection, leaseID string) error
	ApplyLiveInput(ctx context.Context, viewer *capability.LiveSubscription, frame browsercontract.StreamFrame, id string, input browsercontract.LiveInput) (browsercontract.Snapshot, browsercontract.LiveInputResult, error)
	InspectLiveFocus(ctx context.Context, viewer *capability.LiveSubscription, frame browsercontract.StreamFrame, focusID string) (browsercontract.LiveFocusView, error)
	ReleaseLivePointer(ctx context.Context, viewer *capability.LiveSubscription) error
	LiveStreamSnapshot(ctx context.Context, session, id string, mode browsercontract.StreamMode, viewport *browsercontract.Viewport) (browsercontract.Snapshot, error)
	SubscribeFrames(ctx context.Context, session, id string, mode browsercontract.StreamMode, revision int64) (*capability.LiveSubscription, error)
	DeviceBridge() *device.Bridge
	Available() bool
	DirectoryAvailability() (available, canCreate bool)
	List(ctx context.Context, session string) (browsercontract.List, error)
	Get(ctx context.Context, session, id string) (browsercontract.Snapshot, error)
	OpenManual(ctx context.Context, session, id string) (browsercontract.Result, bool, error)
}
