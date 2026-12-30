package contract

import (
	"context"
	"encoding/json"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/process"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"time"
)

// ControlTicket binds a control call to the leased runtime principal. Fresh
// means the durable intent was created by this invocation, not host permission.
type ControlTicket struct {
	WorkID     string
	ProcessIDs map[string]bool
	Owner      hostport.Owner
	ActionID   string
	Fresh      bool
	Reply      *string
}

type ControlStore interface {
	PrepareProcessControl(context.Context, workdata.Work, rttool.Call) (ControlTicket, error)
	DispatchProcessControl(context.Context, workdata.Work, rttool.Call, func(context.Context, ControlTicket) (string, error)) (string, error)
	ProcessControlReply(context.Context, workdata.Work, rttool.Call) (string, bool, error)
}

type ControlRequest struct {
	SessionID     string
	Offset, Limit int
	Timeout       time.Duration
	Data          string
	Keys          []string
	EOF           bool
}

// DecodeControl preserves literal input and validates each operation's fields.
// The host clamps timeouts and log limits.
func DecodeControl(call rttool.Call) (ControlRequest, error) {
	r := ControlRequest{Limit: 200}
	op := call.Name
	if !processcontract.IsControl(call.Name) || call.ID == "" || call.Step < 0 || len(call.Arguments) > 256<<10 {
		return r, execcontract.ErrInvalid
	}
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(call.Arguments), &args) != nil || args == nil {
		return r, execcontract.ErrInvalid
	}
	allowed := map[string]bool{}
	if op != "process.list" {
		allowed["session_id"] = true
	}
	switch op {
	case "process.read_log":
		allowed["offset"], allowed["limit"] = true, true
	case "process.poll":
		allowed["timeout"] = true
	case "process.write":
		allowed["data"], allowed["eof"] = true, true
	case "process.send_keys":
		allowed["keys"], allowed["eof"] = true, true
	}
	for key, value := range args {
		if !allowed[key] || string(value) == "null" {
			return r, execcontract.ErrInvalid
		}
	}
	read := func(key string, target any, required bool) bool {
		v, ok := args[key]
		return !ok && !required || ok && json.Unmarshal(v, target) == nil
	}
	if op != "process.list" && (!read("session_id", &r.SessionID, true) || r.SessionID == "") {
		return r, execcontract.ErrInvalid
	}
	if !read("offset", &r.Offset, false) || !read("limit", &r.Limit, false) || !read("eof", &r.EOF, false) {
		return r, execcontract.ErrInvalid
	}
	var ms int64 = 1000
	if !read("timeout", &ms, false) {
		return r, execcontract.ErrInvalid
	}
	r.Timeout = time.Duration(max(0, min(ms, 120000))) * time.Millisecond
	if !read("data", &r.Data, op == "process.write") || !read("keys", &r.Keys, op == "process.send_keys") {
		return r, execcontract.ErrInvalid
	}
	if op == "process.write" && len(r.Data) > 64<<10 {
		return r, execcontract.ErrInvalid
	}
	if op == "process.send_keys" {
		if _, e := hostport.EncodeKeys(r.Keys); e != nil {
			return r, e
		}
	}
	return r, nil
}
