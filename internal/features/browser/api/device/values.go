// Package device defines the public values of the browser feature.
package device

import (
	source "github.com/dearsprout/sprout/internal/capabilities/browser/device"
)

type Ack = source.Ack
type Bridge = source.Bridge
type Command = source.Command
type Connection = source.Connection
type Device = source.Device

var ErrBlocked = source.ErrBlocked
var ErrBusy = source.ErrBusy
var ErrCapacity = source.ErrCapacity
var ErrConflict = source.ErrConflict
var ErrInvalid = source.ErrInvalid
var ErrLease = source.ErrLease
var ErrOutcomeUnknown = source.ErrOutcomeUnknown
var ErrRejected = source.ErrRejected
var ErrStale = source.ErrStale
var ErrUnavailable = source.ErrUnavailable
var ErrUnsupported = source.ErrUnsupported

type Kind = source.Kind
type Lease = source.Lease
type Scope = source.Scope
