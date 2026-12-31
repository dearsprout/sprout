package process

import (
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

	"context"
	"encoding/json"
	"errors"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"

	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"io"
	"strings"
	"sync"
	"time"
)

type Store interface {
	hostport.Receiver
	StartProcess(context.Context, workdata.Work, hostport.Owner, rttool.Call, func(context.Context) error) error
	ProcessStops(context.Context) ([]processdata.Stop, error)
	ConfirmProcessStop(context.Context, hostport.Owner) error
	PendingProcesses(context.Context) ([]hostport.Owner, error)
	RegisterProcess(context.Context, workdata.Work, rttool.Call) (hostport.Owner, error)
	CommitProcessReply(context.Context, hostport.Completion) error
	ProcessToolReply(context.Context, workdata.Work, rttool.Call) (string, bool, error)
}

type Host interface {
	Start(context.Context, hostport.Owner, hostport.Request) (execcontract.Result, error)
	Await(context.Context, hostport.Owner, string, int) (execcontract.Result, error)
	Kill(context.Context, hostport.Owner, string) (execcontract.Result, error)
	PendingStops() []hostport.Owner
	Outcome(hostport.Owner) (execcontract.Result, error)
	Ack(hostport.Owner, string) error
	Deliver(context.Context, hostport.Receiver) error
}

// Coordinator holds the private dispatch/delivery boundary. Construct it only
// after opening an exclusively owned host, before exposing any exec entrypoint.
// Opening a host never authorizes a tool; permission checks remain upstream.
type Coordinator struct {
	host        Host
	store       Store
	mu          sync.Mutex
	dispatching map[string]int
	invocations map[[32]byte]chan struct{}
}

func Open(ctx context.Context, host Host, store Store) (*Coordinator, error) {
	c := &Coordinator{host: host, store: store, dispatching: map[string]int{}, invocations: map[[32]byte]chan struct{}{}}
	if err := c.StopRevoked(ctx); err != nil {
		return nil, err
	}
	owners, err := store.PendingProcesses(ctx)
	if err != nil {
		return nil, err
	}
	for _, owner := range owners {
		result, err := host.Outcome(owner)
		absent := errors.Is(err, execcontract.ErrNotFound)
		if err != nil && !absent {
			return nil, err
		}
		if absent {
			// The reservation reached the database but execution has no surviving
			// host receipt. Never repeat a possible action to manufacture a result.
			result = execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "failed", FailureKind: "outcome_unknown"}
		}
		if result.Status == "running" {
			continue
		}
		if err := store.ReceiveProcessCompletion(ctx, hostport.Completion{Owner: owner, Result: result}); err != nil {
			return nil, err
		}
		if !absent {
			if err := host.Ack(owner, result.SessionID); err != nil {
				return nil, err
			}
		}
	}
	// Also retries a DB-committed receipt whose host Ack was lost.
	if err := host.Deliver(ctx, store); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Coordinator) Exec(ctx context.Context, work workdata.Work, call rttool.Call) (execcontract.Result, error) {
	return c.exec(ctx, work, call, false)
}

// ExecModel is the model wire entrypoint. It returns the exact committed text;
// only a committed current model receipt can be replayed.
func (c *Coordinator) ExecModel(ctx context.Context, work workdata.Work, call rttool.Call) (string, error) {
	store, ok := c.store.(modelReplyStore)
	if !ok {
		return "", execcontract.ErrUnavailable
	}
	if _, err := c.exec(ctx, work, call, true); err != nil {
		return "", err
	}
	reply, found, err := store.ProcessModelReply(ctx, work, call)
	if err != nil {
		return "", err
	}
	if !found {
		return "", execcontract.ErrConflict
	}
	return reply, nil
}

type modelReplyStore interface {
	CommitProcessModelReply(context.Context, hostport.Completion) error
	ProcessModelReply(context.Context, workdata.Work, rttool.Call) (string, bool, error)
}

func (c *Coordinator) exec(ctx context.Context, work workdata.Work, call rttool.Call, model bool) (reply execcontract.Result, resultErr error) {
	// Every return path has the same wire budget, including uncertain failures.
	defer func() { reply = ToolReply(reply) }()
	var input struct {
		hostport.Request
		Purpose string `json:"purpose"`
	}
	decoder := json.NewDecoder(strings.NewReader(call.Arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	request := input.Request
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	// Serialize retries of one action without holding the delivery/cancellation
	// lock across a foreground wait. Each waiter re-reads the durable reply.
	key := workdata.ToolExecutionDigest(work.ID, call.ID, call.Step)
	for {
		c.mu.Lock()
		done, busy := c.invocations[key]
		if !busy {
			done = make(chan struct{})
			c.invocations[key] = done
			c.mu.Unlock()
			defer func() { c.mu.Lock(); delete(c.invocations, key); close(done); c.mu.Unlock() }()
			break
		}
		c.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return execcontract.Result{}, ctx.Err()
		}
	}
	if reply, found, err := c.store.ProcessToolReply(ctx, work, call); err != nil || found {
		var result execcontract.Result
		if err == nil {
			err = json.Unmarshal([]byte(reply), &result)
		}
		return result, err
	}
	if model {
		command, err := execcontract.ParseInvocation(request.Command, request.Cwd)
		if err != nil || !work.CanExecuteCommand() || request.PTY || request.Stdin != nil || len(request.Env) != 0 || request.Background {
			return execcontract.Result{}, execcontract.ErrInvalid
		}
		request.Prepared = &command
		request.Unattended = work.BackgroundCommand()
	}
	c.mu.Lock()
	owner, err := c.store.RegisterProcess(ctx, work, call)
	if err != nil {
		c.mu.Unlock()
		return execcontract.Result{}, err
	}
	c.dispatching[owner.ActionID]++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.dispatching[owner.ActionID]--
		if c.dispatching[owner.ActionID] == 0 {
			delete(c.dispatching, owner.ActionID)
		}
	}()
	var result execcontract.Result
	launchCtx, launchCancel := context.WithTimeout(ctx, 5*time.Second)
	runErr := c.store.StartProcess(launchCtx, work, owner, call, func(startCtx context.Context) error {
		var err error
		result, err = c.host.Start(startCtx, owner, request)
		return err
	})
	launchCancel()
	if runErr != nil && result.Status == "running" {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		stopped, err := c.host.Kill(stopCtx, owner, result.SessionID)
		cancel()
		if err != nil {
			return result, errors.Join(runErr, err)
		}
		result = stopped
	}
	if runErr == nil && result.Status == "running" {
		yield := 10000
		if request.YieldMS != nil {
			yield = *request.YieldMS
		}
		if request.Background {
			yield = 0
		}
		result, runErr = c.host.Await(ctx, owner, result.SessionID, yield)
	}
	if result.SessionID == "" {
		var inspectErr error
		result, inspectErr = c.host.Outcome(owner)
		if errors.Is(inspectErr, execcontract.ErrNotFound) {
			result = execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "failed", FailureKind: "not_started"}
		} else if inspectErr != nil {
			return result, errors.Join(runErr, inspectErr)
		}
	}
	// A cancelled tool context must not lose a completed receipt. If this short
	// commit cannot finish, the host outbox/startup reconciliation will retry it.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	commit := c.store.CommitProcessReply
	if model {
		commit = c.store.(modelReplyStore).CommitProcessModelReply
	}
	if err := commit(save, hostport.Completion{Owner: owner, Result: result}); err != nil {
		return result, errors.Join(runErr, err)
	}
	if result.Status != "running" {
		// The committed reply is authoritative. Ack is host outbox cleanup;
		// failure leaves it available for Deliver/startup to retry idempotently.
		_ = c.host.Ack(owner, result.SessionID)
	}
	return result, nil
}

// RunDelivery transfers receipts without calling process.poll or asking a
// model to chase results. Short durable scans also cover missed notifications.
// The daemon integration must own this goroutine and its cancellation. It is
// deliberately not started by a constructor or registered as a model tool.
func (c *Coordinator) RunDelivery(ctx context.Context) error {
	delay := time.Duration(0)
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		err := errors.Join(c.StopRevoked(ctx), c.host.Deliver(ctx, c))
		delay = 250 * time.Millisecond
		if err != nil {
			delay = time.Second
		}
	}
}

// Foreground returns race the host's terminal notification. Defer transfer while
// its initiating invocation is still deciding inline versus background result.
func (c *Coordinator) ReceiveProcessCompletion(ctx context.Context, result hostport.Completion) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	busy := c.dispatching[result.Owner.ActionID] > 0
	if busy {
		return execcontract.ErrBusy
	}
	return c.store.ReceiveProcessCompletion(ctx, result)
}

// StopRevoked retries durable stop requests. A failed or timed-out Kill remains
// pending. No PID is used and no unrelated agent/process can be selected.
func (c *Coordinator) StopRevoked(ctx context.Context) error {
	var failures []error
	for _, owner := range c.host.PendingStops() {
		stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := c.host.Kill(stopCtx, owner, hostport.ProcessID(owner))
		cancel()
		if err != nil {
			failures = append(failures, err)
		}
	}
	requests, err := c.store.ProcessStops(ctx)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for _, request := range requests {
		owner := request.Owner
		result, err := c.host.Outcome(owner)
		absent := errors.Is(err, execcontract.ErrNotFound)
		if err != nil && !absent {
			failures = append(failures, err)
			continue
		}
		if absent {
			result = execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "failed", FailureKind: "outcome_unknown"}
		}
		if result.Status == "running" {
			stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			result, err = c.host.Kill(stopCtx, owner, result.SessionID)
			cancel()
			if err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if result.Status != "completed" && result.Status != "failed" {
			failures = append(failures, execcontract.ErrRunning)
			continue
		}
		c.mu.Lock()
		busy := c.dispatching[owner.ActionID] > 0
		c.mu.Unlock()
		if busy {
			continue
		}
		if request.AwaitingResult {
			if err := c.store.ReceiveProcessCompletion(ctx, hostport.Completion{Owner: owner, Result: result}); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if !absent {
			if err := c.host.Ack(owner, result.SessionID); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if err := c.store.ConfirmProcessStop(ctx, owner); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
