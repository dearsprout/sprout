package process

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import ()

// ModelPollReply reports the host observation. The runtime outbox decides
// automatic delivery and supplies the optional completionDelivery string.
func ModelPollReply(full execcontract.Result, completionDelivery string) (string, error) {
	if !processStatus(full.Status) || full.SessionID == "" || full.OutputChars == nil || full.OutputTail == nil || *full.OutputChars < 0 {
		return "", execcontract.ErrInvalid
	}
	if completionDelivery != "" && completionDelivery != "automatic" {
		return "", execcontract.ErrInvalid
	}
	r := ToolReply(full)
	out := processExitFields(r)
	out["stdout"], out["stderr"], out["durationMs"] = r.Stdout, r.Stderr, r.DurationMS
	out["truncated"], out["totalOutputChars"], out["tail"] = r.Truncated, *r.OutputChars, *r.OutputTail
	if r.Resources != nil {
		out["resources"] = r.Resources
	}
	if completionDelivery != "" {
		// Automatic delivery omits duplicate stream and tail data.
		if r.Stdout != "" || r.Stderr != "" || *r.OutputTail != "" {
			return "", execcontract.ErrInvalid
		}
		out["completionDelivery"] = completionDelivery
	}
	return marshalModelReply(out)
}

// ModelKillReply reports the observed process state, not an invented "killed"
// state. Null exit fields remain present, and output/resources are not emitted.
func ModelKillReply(r execcontract.Result) (string, error) {
	if !processStatus(r.Status) || r.SessionID == "" {
		return "", execcontract.ErrInvalid
	}
	return marshalModelReply(processExitFields(r))
}

// ModelInputReply is shared by write/send_keys. Only a successful host write
// reaches this adapter; uncertain outcomes must be returned as errors instead.
func ModelInputReply(r hostport.InputResult) (string, error) {
	if r.SessionID == "" || r.BytesWritten < 0 {
		return "", execcontract.ErrInvalid
	}
	return marshalModelReply(map[string]any{"status": "ok", "sessionId": r.SessionID, "bytesWritten": r.BytesWritten, "eof": r.StdinClosed})
}

func processStatus(s string) bool { return s == "running" || s == "completed" || s == "failed" }
func processExitFields(r execcontract.Result) map[string]any {
	var failure any
	if kind := modelFailure(r); kind != "" {
		failure = kind
	}
	return map[string]any{"status": r.Status, "sessionId": r.SessionID, "exitCode": r.ExitCode, "exitSignal": r.SignalNumber, "failureKind": failure}
}

// ModelClearReply follows a successful host Clear; the supplied ID remains in
// the reply even though the process has disappeared from subsequent reads.
func ModelClearReply(id string) (string, error) {
	if id == "" {
		return "", execcontract.ErrInvalid
	}
	return marshalModelReply(map[string]any{"status": "cleared", "sessionId": id})
}
