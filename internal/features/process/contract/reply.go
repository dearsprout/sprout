package contract

import (
	"crypto/sha256"
	"encoding/json"
	"strings"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

// CallDigest binds the full admitted call, not just its id/round. Whitespace in
// command and stdin is meaningful, so argument strings are never normalized.
func CallDigest(call rttool.Call) []byte {
	b, _ := json.Marshal(call)
	h := sha256.Sum256(b)
	return h[:]
}

func CommandReview(cmd execcontract.Command) permissions.ExecReview {
	scope, description := cmd.Review()
	return permissions.ExecReview{Scope: scope, State: description, Operation: cmd.Operation(), Automatic: cmd.Automatic()}
}

// MatchesExecReview rechecks the command, scope and description before dispatch.
func MatchesExecReview(call rttool.Call, reviewed string, review permissions.ExecReview) bool {
	var request struct {
		Command string `json:"command"`
		Workdir string `json:"workdir"`
	}
	if call.Name != "process.exec" || json.Unmarshal([]byte(call.Arguments), &request) != nil || request.Command != reviewed {
		return false
	}
	cmd, err := execcontract.ParseInvocation(request.Command, request.Workdir)
	return err == nil && CommandReview(cmd) == review
}

// RevokedResult keeps the termination receipt without forwarding data
// collected before the permission change to a later model call.
func RevokedResult(r execcontract.Result) execcontract.Result {
	kind := "authority_revoked"
	if r.FailureKind == "killed" {
		kind = "killed"
	}
	return execcontract.Result{SessionID: r.SessionID, Status: "failed", FailureKind: kind, DurationMS: r.DurationMS, Cwd: r.Cwd}
}

// NormalizeOutput is shared by the full private completion and the bounded
// model receipt so the added merged-tail observation cannot introduce jsonb NUL.
// It returns owned text pointers and does not truncate the full completion.
func NormalizeOutput(result execcontract.Result) execcontract.Result {
	clean := func(text string) string {
		return redact.Explicit(strings.ReplaceAll(strings.ToValidUTF8(text, "�"), "\x00", "�"))
	}
	result.Stdout, result.Stderr = clean(result.Stdout), clean(result.Stderr)
	if result.OutputTail != nil {
		tail := clean(*result.OutputTail)
		result.OutputTail = &tail
	}
	return result
}
