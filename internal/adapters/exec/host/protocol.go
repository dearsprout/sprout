// Package host owns confined shell processes. It is deliberately separate
// from model tool registration: a configured sandbox is not itself authority.
package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"strings"
	"unicode/utf8"
)

func validate(owner hostport.Owner, req hostport.Request) error {
	// A terminal has no pipe-style half-close. Reject piped stdin with a PTY
	// to avoid dropping input or signaling a false EOF.
	if req.PTY && req.Stdin != nil {
		return execcontract.ErrInvalid
	}
	if owner.SessionID == "" || owner.AgentID == "" || owner.ActionID == "" || len(owner.SessionID)+len(owner.AgentID)+len(owner.ActionID) > 1024 {
		return execcontract.ErrInvalid
	}
	if strings.TrimSpace(req.Command) == "" || len(req.Command) > 64<<10 || !utf8.ValidString(req.Command) || strings.ContainsRune(req.Command, 0) {
		return execcontract.ErrInvalid
	}
	if req.Stdin != nil && (len(*req.Stdin) > 64<<10 || !utf8.ValidString(*req.Stdin)) {
		return execcontract.ErrInvalid
	}
	if req.YieldMS != nil && (*req.YieldMS < 0 || *req.YieldMS > 120000) {
		return execcontract.ErrInvalid
	}
	if len(req.Env) > 64 {
		return execcontract.ErrInvalid
	}
	n := 0
	for key, value := range req.Env {
		if key == "" || len(key) > 128 || len(value) > 8192 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return execcontract.ErrInvalid
		}
		for i, c := range []byte(key) {
			if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
				return execcontract.ErrInvalid
			}
		}
		n += len(key) + len(value)
	}
	if n > 64<<10 {
		return execcontract.ErrInvalid
	}
	return nil
}
