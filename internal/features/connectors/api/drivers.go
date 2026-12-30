package api

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/capabilities/connector"
	"time"
)

type ConnectorPermissions interface {
	MethodPermissionInventory(ctx context.Context) (connector.MethodPermissionInventory, error)
	MethodPermissions(ctx context.Context, id string) (connector.MethodPermissionSnapshot, error)
	ResetMethodPermissions(ctx context.Context, id, revision string) (connector.MethodPermissionSnapshot, error)
	SetMethodPermission(ctx context.Context, id string, change connector.MethodPermissionChange) (connector.MethodPermissionSnapshot, error)
}

type ConnectorAccounts interface {
	Install(ctx context.Context, id string, notify func()) (connector.Entry, bool, error)
	AccountSnapshot(ctx context.Context, id string) ([]connector.Account, bool, error)
	AddAccount(ctx context.Context, id string) (connector.ConnectInfo, error)
	ConnectInfo(ctx context.Context, id string) (connector.ConnectInfo, error)
	Disconnect(ctx context.Context, id string) (connector.DisconnectResult, error)
	Get(ctx context.Context, id string) (connector.Entry, error)
	HasLiveGateway() bool
	Icon(id string, dark bool) ([]byte, string, error)
	List(ctx context.Context) ([]connector.Entry, error)
	Reconnect(ctx context.Context, id, accountID string) (connector.ConnectInfo, error)
	ScopeLink(ctx context.Context, id, methodID, accountID string) (connector.ConnectInfo, error)
	ScopeStatus(ctx context.Context, id, methodID, accountID string) (connector.Access, error)
	Unlink(ctx context.Context, id, accountID string) (connector.UnlinkResult, error)
}

type ConnectorCatalog interface {
	ConnectorPermissions
	ConnectorAccounts
}

type Builtins interface {
	DeviceCapabilities(context.Context, string) ([]DeviceCapability, error)
	PutDeviceCapability(context.Context, DeviceCapability) (DeviceCapability, error)
	PutDeviceSnapshot(context.Context, string, string, json.RawMessage) (time.Time, error)
	PollDevice(context.Context, string, time.Duration) ([]DeviceRequest, error)
	CompleteDevice(string, string, DeviceResult) error
	SetCredential(context.Context, string, connector.CredentialInput) (Entry, error)
	StartSignIn(context.Context, string) (connector.SignIn, error)
	CancelSignIn(context.Context, string, string) (connector.SignInStatus, error)
	SignInStatus(context.Context, string, string) (connector.SignInStatus, error)
}
