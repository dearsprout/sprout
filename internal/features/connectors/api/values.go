// Package api defines the public values of the connectors feature.
package api

import (
	source "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Access = source.Access
type AccessState = source.AccessState
type Account = source.Account

const Auth = source.Auth

type ConnectInfo = source.ConnectInfo
type ConnectionState = source.ConnectionState
type DisconnectResult = source.DisconnectResult
type Entry = source.Entry
type CredentialInput = source.CredentialInput

var ErrApprovalRequired = source.ErrApprovalRequired
var ErrInvalidInvocation = source.ErrInvalidInvocation
var ErrNotFound = source.ErrNotFound
var ErrNoIPhone = source.ErrNoIPhone
var ErrPermissionConflict = source.ErrPermissionConflict
var ErrPermissionDenied = source.ErrPermissionDenied
var ErrPermissionWriteUnknown = source.ErrPermissionWriteUnknown
var ErrUnavailable = source.ErrUnavailable

const Granted = source.Granted

type MethodPermissionChange = source.MethodPermissionChange
type MethodPermissionInventory = source.MethodPermissionInventory
type MethodPermissionSnapshot = source.MethodPermissionSnapshot

const Missing = source.Missing

type UnlinkResult = source.UnlinkResult

type DeviceCapability = source.DeviceCapability
type DeviceRequest = source.DeviceRequest
type DeviceResult = source.DeviceResult

var ErrDeviceConflict = source.ErrDeviceConflict
var ErrCredentialRejected = source.ErrCredentialRejected
var ErrProviderUnreachable = source.ErrProviderUnreachable
var ErrMusicRuntime = source.ErrMusicRuntime
