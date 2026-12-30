package dispatch

import (
	"context"
	"errors"
	"strings"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func ConnectorError(work workdata.Work, err error) string {
	if work.ConnectorFollowup() && errors.Is(err, connectorcontract.ErrConnect) {
		return "账号未连接或需要重新连接，定时任务无法发起连接。"
	}
	return safeError(err)
}

func safeError(err error) string {
	if message := browsercontract.StartupMessage(err); message != "" {
		return message
	}
	var input tool.InputError
	var device connectorcontract.DeviceFailure
	if safe := media.ImageGenerationError(err); safe != nil {
		return safe.Error()
	}
	switch {
	case errors.As(err, &input):
		return input.Error()
	case errors.Is(err, recorderr.ErrNotFound):
		return "record not found in this conversation"
	case errors.Is(err, workdata.ErrBrowserReported):
		return err.Error()
	case errors.Is(err, recorderr.ErrConflict):
		return "record changed or already exists"
	case errors.Is(err, recorderr.ErrInvalid):
		return strings.TrimPrefix(err.Error(), recorderr.ErrInvalid.Error()+": ")
	case errors.Is(err, skills.ErrUnavailable):
		return "this skill is disabled or missing a required permission"
	case errors.Is(err, execcontract.ErrOutcomeUnknown):
		return "process control outcome is unknown; inspect stored state before deciding whether to retry"
	case errors.Is(err, workspacefs.ErrOutcomeUnknown):
		return "file action outcome is unknown; read the file and inspect its current state before retrying"
	case errors.Is(err, connectorcontract.ErrParcelPhone), errors.Is(err, connectorcontract.ErrParcelBalance):
		return err.Error()
	case errors.Is(err, connectorcontract.ErrMailOperationUnknown):
		return connectorcontract.ErrMailOperationUnknown.Error()
	case errors.Is(err, connectorcontract.ErrMailUnknown):
		return connectorcontract.ErrMailUnknown.Error()
	case errors.Is(err, connectorcontract.ErrDeviceUnknown):
		return connectorcontract.ErrDeviceUnknown.Error()
	case errors.As(err, &device):
		return device.Error()
	case errors.Is(err, connectorcontract.ErrNoIPhone):
		return connectorcontract.ErrNoIPhone.Error()
	case errors.Is(err, connectorcontract.ErrMusicRuntime):
		return connectorcontract.ErrMusicRuntime.Error()
	case errors.Is(err, connectorcontract.ErrRateLimit), errors.Is(err, connectorcontract.ErrConnect), errors.Is(err, connectorcontract.ErrOffline), errors.Is(err, connectorcontract.ErrQuota), errors.Is(err, connectorcontract.ErrProviderUnreachable):
		return err.Error()
	case errors.Is(err, connectorcontract.ErrNotFound), errors.Is(err, connectorcontract.ErrUnavailable),
		errors.Is(err, connectorcontract.ErrInvalidInvocation), errors.Is(err, connectorcontract.ErrPermissionDenied),
		errors.Is(err, connectorcontract.ErrApprovalRequired), errors.Is(err, connectorcontract.ErrResponsePolicyUnavailable):
		return err.Error()
	case errors.Is(err, connectorcontract.ErrResponseWithheld) && errors.Is(err, connectorcontract.ErrInvocationUnknown):
		return "connector result withheld after dispatch; outcome is unknown, inspect the provider state before retrying"
	case errors.Is(err, connectorcontract.ErrResponseWithheld):
		return err.Error()
	case errors.Is(err, connectorcontract.ErrInvocationUnknown):
		return "connector outcome is unknown; inspect the provider state before retrying"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "tool operation interrupted; inspect the current state before retrying"
	default:
		return "tool operation failed; inspect the current state before retrying"
	}
}
