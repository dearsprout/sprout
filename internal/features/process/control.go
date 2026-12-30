package process

import (
	"context"
	"encoding/json"
	"errors"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"time"
)

type ControlHost interface {
	Log(hostport.Owner, string, int, int) (hostport.Log, error)
	Snapshots(hostport.Owner) []hostport.Snapshot
	PollAction(context.Context, hostport.Owner, string, string, time.Duration) (execcontract.Result, error)
	PollReceipt(hostport.Owner, string, string, time.Duration) (execcontract.Result, bool, error)
	Write(context.Context, hostport.Owner, string, string, string, bool) (hostport.InputResult, error)
	SendKeys(context.Context, hostport.Owner, string, string, []string, bool) (hostport.InputResult, error)
	InputReceipt(hostport.Owner, string, string, string, bool) (hostport.InputResult, bool, error)
	Kill(context.Context, hostport.Owner, string) (execcontract.Result, error)
	Clear(hostport.Owner, string) error
}

// ControlModel never starts exec or grants authority. The store validates the
// live checkpoint and process owner, and serializes short side effects with
// cancellation. Long poll waits run outside the database write transaction.
func (c *Coordinator) ControlModel(ctx context.Context, work workdata.Work, call rttool.Call) (reply string, resultErr error) {
	attempted := false
	defer func() {
		if resultErr != nil && attempted {
			resultErr = errors.Join(execcontract.ErrOutcomeUnknown, resultErr)
		}
	}()
	op := call.Name
	req, err := processdata.DecodeControl(call)
	if err != nil {
		return "", err
	}
	store, ok := c.store.(processdata.ControlStore)
	if !ok {
		return "", execcontract.ErrUnavailable
	}
	host, ok := c.host.(ControlHost)
	if !ok {
		return "", execcontract.ErrUnavailable
	}
	release, err := c.lockInvocation(ctx, work, call)
	if err != nil {
		return "", err
	}
	defer release()
	ticket, err := store.PrepareProcessControl(ctx, work, call)
	if err != nil {
		return "", err
	}
	if ticket.Reply != nil {
		return *ticket.Reply, nil
	}
	var pollReply string
	if op == "process.poll" {
		var result execcontract.Result
		if ticket.Fresh {
			attempted = true
			result, err = host.PollAction(ctx, ticket.Owner, req.SessionID, ticket.ActionID, req.Timeout)
			if err != nil && knownControlNoEffect(err) {
				attempted = false
			}
		} else {
			attempted = true
			var found bool
			result, found, err = host.PollReceipt(ticket.Owner, req.SessionID, ticket.ActionID, req.Timeout)
			if err == nil && found {
				attempted = true
			}
			if err == nil && !found {
				err = execcontract.ErrOutcomeUnknown
			}
		}
		if err != nil {
			return "", err
		}
		pollReply, err = ModelPollReply(result, "")
		if err != nil {
			return "", err
		}
	}
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return store.DispatchProcessControl(short, work, call, func(ctx context.Context, current processdata.ControlTicket) (string, error) {
		if current.Owner != ticket.Owner || current.ActionID != ticket.ActionID {
			return "", execcontract.ErrConflict
		}
		switch op {
		case "process.poll":
			return pollReply, nil
		case "process.list":
			items := host.Snapshots(current.Owner)
			if current.WorkID != "" {
				visible := items[:0]
				for _, item := range items {
					if current.ProcessIDs[item.ID] {
						visible = append(visible, item)
					}
				}
				items = visible
			}
			return ModelListReply(items)
		case "process.read_log":
			r, e := host.Log(current.Owner, req.SessionID, req.Offset, req.Limit)
			if e != nil {
				return "", e
			}
			return ModelLogReply(r)
		case "process.write", "process.send_keys":
			attempted = true
			var r hostport.InputResult
			var e error
			if !ticket.Fresh {
				data := req.Data
				if op == "process.send_keys" {
					b, _ := hostport.EncodeKeys(req.Keys)
					data = string(b)
				}
				var found bool
				r, found, e = host.InputReceipt(current.Owner, req.SessionID, current.ActionID, data, req.EOF)
				if e == nil && !found {
					e = execcontract.ErrOutcomeUnknown
				}
			} else if op == "process.write" {
				r, e = host.Write(ctx, current.Owner, req.SessionID, current.ActionID, req.Data, req.EOF)
			} else {
				r, e = host.SendKeys(ctx, current.Owner, req.SessionID, current.ActionID, req.Keys, req.EOF)
			}
			if e != nil {
				if ticket.Fresh && knownControlNoEffect(e) {
					attempted = false
				}
				return "", e
			}
			return ModelInputReply(r)
		case "process.kill":
			if !ticket.Fresh {
				return "", execcontract.ErrOutcomeUnknown
			}
			attempted = true
			r, e := host.Kill(ctx, current.Owner, req.SessionID)
			if e != nil {
				if knownControlNoEffect(e) {
					attempted = false
				}
				return "", e
			}
			return ModelKillReply(r)
		case "process.clear":
			if !ticket.Fresh {
				return "", execcontract.ErrOutcomeUnknown
			}
			attempted = true
			if e := host.Clear(current.Owner, req.SessionID); e != nil {
				if knownControlNoEffect(e) {
					attempted = false
				}
				return "", e
			}
			return ModelClearReply(req.SessionID)
		}
		return "", execcontract.ErrInvalid
	})
}

func (c *Coordinator) lockInvocation(ctx context.Context, work workdata.Work, call rttool.Call) (func(), error) {
	key := workdata.ToolExecutionDigest(work.ID, call.ID, call.Step)
	for {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		c.mu.Lock()
		done, busy := c.invocations[key]
		if !busy {
			done = make(chan struct{})
			c.invocations[key] = done
			c.mu.Unlock()
			return func() { c.mu.Lock(); delete(c.invocations, key); close(done); c.mu.Unlock() }, nil
		}
		c.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// VerifyControlReply checks persistence envelopes without re-projecting them.
// Exact text is stored with a digest so upgrades cannot silently rewrite it.
func VerifyControlReply(reply string) error {
	if len(reply) > 512<<10 || !json.Valid([]byte(reply)) {
		return execcontract.ErrInvalid
	}
	var value any
	if json.Unmarshal([]byte(reply), &value) != nil {
		return execcontract.ErrInvalid
	}
	switch value.(type) {
	case map[string]any, []any:
		return nil
	}
	return execcontract.ErrInvalid
}

// These host errors are checked before any consuming read or input/stop action.
// Database and transport failures after dispatch do not establish non-execution.
func knownControlNoEffect(err error) bool {
	for _, known := range []error{execcontract.ErrNotFound, execcontract.ErrInvalid, execcontract.ErrConflict, execcontract.ErrCompletionQueued, execcontract.ErrInputClosed, execcontract.ErrRunning, execcontract.ErrBusy, execcontract.ErrUnavailable} {
		if errors.Is(err, known) {
			return true
		}
	}
	return false
}
