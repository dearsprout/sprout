package process

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

// ModelExecReply formats running and terminal process results for the model.
// The authorization layer attaches approval and egress details.
func ModelExecReply(ctx context.Context, full execcontract.Result) (string, error) {
	r := ToolReply(full)
	var out map[string]any
	switch r.Status {
	case "running":
		out = map[string]any{"status": "running", "sessionId": r.SessionID}
		if r.BackgroundedAfterMS != nil {
			out["backgroundedAfterMs"] = *r.BackgroundedAfterMS
			out["note"] = strings.NewReplacer("{elapsed_ms}", strconv.Itoa(*r.BackgroundedAfterMS), "{limit_ms}", "120000").Replace(promptdata.Resolve(ctx, "process/background-note"))
		}
	case "completed", "failed":
		out = map[string]any{"cwd": r.Cwd, "durationMs": r.DurationMS, "exitCode": r.ExitCode}
		if r.Resources != nil {
			out["resources"] = r.Resources
		}
		if r.SignalNumber != nil {
			out["exitSignal"] = *r.SignalNumber
		}
		if kind := modelFailure(r); kind != "" {
			out["failureKind"] = kind
		}
		if r.CoreDumped != nil && *r.CoreDumped {
			out["coreDumped"] = true
		}
		if r.FailureKind == "unsupported_platform" {
			out["note"] = "当前系统不支持这项命令或缺少所需隔离能力。"
		}
		if strings.Contains(r.Stderr, "Operation not permitted") || strings.Contains(r.Stderr, "Permission denied") || strings.Contains(r.Stderr, "Read-only file system") {
			out["note"] = "沙箱或系统拒绝访问。凭据和实例私有数据属于受保护位置，用户授权不会解除位置保护。系统隐私权限需在主机设置中处理。"
		}
		if r.FailureKind == "timeout" {
			out["timedOut"] = true
		}
		if r.Stdout != "" {
			out["stdout"] = r.Stdout
		}
		if r.Stderr != "" {
			out["stderr"] = r.Stderr
		}
		if r.Truncated {
			// The host captures the merged tail before per-stream model truncation.
			// Concatenating stdout/stderr here would invent their relative order.
			if r.OutputTail == nil || r.OutputChars == nil {
				return "", execcontract.ErrInvalid
			}
			out["id"], out["truncated"] = r.SessionID, true
			out["totalOutputChars"] = *r.OutputChars
			out["tail"] = strings.ReplaceAll(strings.ToValidUTF8(*r.OutputTail, "�"), "\x00", "�")
		}
	default:
		return "", execcontract.ErrInvalid
	}
	return marshalModelReply(out)
}

// Map ordinary exits to failure codes. Resource limits and uncertain
// recovery outcomes keep their own failure kinds.
func modelFailure(r execcontract.Result) string {
	if r.FailureKind != "" && r.FailureKind != "exit_error" {
		return r.FailureKind
	}
	if r.SignalNumber != nil {
		switch *r.SignalNumber {
		case 9:
			return "subprocess.sigkill_or_oom"
		case 15:
			return "subprocess.sigterm"
		default:
			return "subprocess.signal"
		}
	}
	if r.ExitCode != nil && *r.ExitCode != 0 {
		return "subprocess.nonzero_exit"
	}
	return r.FailureKind
}

// ModelLogReply uses the log serializer's explicit nullable exit fields, not
// the terminal exec serializer's omission rules.
func ModelLogReply(log hostport.Log) (string, error) {
	var failure any
	if kind := modelFailure(log.Result); kind != "" {
		failure = kind
	}
	lines := make([]string, len(log.Lines))
	for i, line := range log.Lines {
		lines[i] = strings.ReplaceAll(strings.ToValidUTF8(line, "�"), "\x00", "�")
	}
	tail := strings.ReplaceAll(strings.ToValidUTF8(log.Tail, "�"), "\x00", "�")
	out := map[string]any{"sessionId": log.SessionID, "status": log.Status,
		"exitCode": log.ExitCode, "exitSignal": log.SignalNumber, "failureKind": failure,
		"offset": log.Offset, "limit": log.Limit, "lines": lines, "nextOffset": log.NextOffset,
		"totalLines": log.TotalLines, "truncated": log.Truncated, "tail": tail}
	if log.Resources != nil {
		out["resources"] = log.Resources
	}
	return marshalModelReply(out)
}

func marshalModelReply(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(raw) > 512<<10 {
		return "", execcontract.ErrInvalid
	}
	return string(raw), nil
}

// ModelListReply keeps nullable fields and omits unavailable resources.
// The host isolates snapshots by session and agent before returning them.
func ModelListReply(snapshots []hostport.Snapshot) (string, error) {
	out := make([]map[string]any, 0, len(snapshots))
	for _, s := range snapshots {
		r := execcontract.Result{ExitCode: s.ExitCode, SignalNumber: s.ExitSignal}
		if s.FailureKind != nil {
			r.FailureKind = *s.FailureKind
		}
		var failure any
		if kind := modelFailure(r); kind != "" {
			failure = kind
		}
		row := map[string]any{"id": s.ID, "command": s.Command, "pid": s.PID, "cwd": s.Cwd,
			"status": s.Status, "exitCode": s.ExitCode, "exitSignal": s.ExitSignal, "failureKind": failure,
			"coreDumped": s.CoreDumped, "backgrounded": s.Backgrounded, "durationMs": s.DurationMS,
			"totalOutputChars": s.TotalOutputChars, "truncated": s.Truncated, "pty": s.PTY}
		if s.Resources != nil {
			row["resources"] = s.Resources
		}
		out = append(out, row)
	}
	return marshalModelReply(out)
}
