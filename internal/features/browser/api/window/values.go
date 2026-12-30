// Package window defines the public values of the browser feature.
package window

import (
	source "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

type Action = source.Action
type EditableRect = source.EditableRect

var ErrAmbiguous = source.ErrAmbiguous
var ErrBlocked = source.ErrBlocked
var ErrBusy = source.ErrBusy
var ErrCapacity = source.ErrCapacity
var ErrControl = source.ErrControl
var ErrCovered = source.ErrCovered
var ErrDeviceOffline = source.ErrDeviceOffline
var ErrDevicePreview = source.ErrDevicePreview
var ErrDisabled = source.ErrDisabled
var ErrHistory = source.ErrHistory
var ErrInvalid = source.ErrInvalid
var ErrMoving = source.ErrMoving
var ErrNetworkUnavailable = source.ErrNetworkUnavailable
var ErrNotEditable = source.ErrNotEditable
var ErrNotVisible = source.ErrNotVisible
var ErrOutcomeUnknown = source.ErrOutcomeUnknown
var ErrPreviewUnavailable = source.ErrPreviewUnavailable
var ErrStale = source.ErrStale
var ErrStaleFocus = source.ErrStaleFocus
var ErrUnavailable = source.ErrUnavailable
var ErrUnsupported = source.ErrUnsupported
var ErrWindowEnded = source.ErrWindowEnded

func ErrorCode(err error) string { return source.ErrorCode(err) }

type LiveFocus = source.LiveFocus
type LiveInput = source.LiveInput
type Result = source.Result
type Snapshot = source.Snapshot

const StreamControl = source.StreamControl

type StreamFrame = source.StreamFrame
type StreamMode = source.StreamMode
type Viewport = source.Viewport

const StreamObserve = source.StreamObserve
const User = source.User
