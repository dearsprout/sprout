package device

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var testScope = Scope{SessionID: "chat-1", RunID: "run-1", WindowID: "window-1"}

func grant(t *testing.T, b *Bridge, installation string, capabilities []Kind) (*Connection, Lease) {
	t.Helper()
	connection, err := b.Register(installation, capabilities)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := connection.Grant(testScope, "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	return connection, lease
}

type completion struct {
	result Result
	err    error
}

func executeAsync(ctx context.Context, b *Bridge, installation string, lease Lease, request Request) <-chan completion {
	done := make(chan completion, 1)
	go func() {
		result, err := b.Execute(ctx, installation, lease.ID, lease.Scope, request)
		done <- completion{result, err}
	}()
	return done
}

func next(t *testing.T, connection *Connection) Command {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	command, err := connection.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return command
}

func ackFor(command Command, status Status) Ack {
	return Ack{
		ActionID: command.ActionID, LeaseID: command.LeaseID, Scope: command.Scope,
		Revision: command.Revision, Status: status,
	}
}

func TestTypedCommandsUseCurrentReferencesAndOneAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		defer b.Close()
		c, lease := grant(t, b, "ios-1", []Kind{Observe, Click, Type})
		if _, err := b.Execute(t.Context(), "ios-2", lease.ID, lease.Scope, Request{ActionID: "observe-1", Kind: Observe}); !errors.Is(err, ErrLease) {
			t.Fatalf("foreign connection error = %v", err)
		}
		wrong := lease.Scope
		wrong.WindowID = "other"
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, wrong, Request{ActionID: "observe-1", Kind: Observe}); !errors.Is(err, ErrLease) {
			t.Fatalf("wrong window error = %v", err)
		}
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "click-1", Kind: Click, Args: Arguments{Ref: "absent"}}); !errors.Is(err, ErrStale) {
			t.Fatalf("unobserved reference error = %v", err)
		}
		request := Request{ActionID: "observe-1", Kind: Observe}
		first := executeAsync(t.Context(), b, "ios-1", lease, request)
		command := next(t, c)
		if command.Scope != testScope || command.Revision != 1 || command.LeaseID != lease.ID || command.Request != request ||
			command.Deadline.Location() != time.UTC || !command.Deadline.Before(lease.ExpiresAt) {
			t.Fatalf("first command = %+v", command)
		}
		wire, err := json.Marshal(command)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(wire, &fields); err != nil || len(fields) != 9 {
			t.Fatalf("unexpected command fields %s, %v", wire, err)
		}
		for _, field := range []string{"actionId", "leaseId", "sessionId", "runId", "windowId", "revision", "deadline", "kind", "args"} {
			if _, exists := fields[field]; !exists {
				t.Fatalf("missing command field %s", field)
			}
		}
		duplicate := executeAsync(t.Context(), b, "ios-1", lease, request)
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "observe-2", Kind: Observe}); !errors.Is(err, ErrBusy) {
			t.Fatalf("concurrent different command error = %v", err)
		}
		withStatus := ackFor(command, Applied)
		withStatus.Snapshot = &Snapshot{
			URL: "https://example.com/?redacted=private#private", Title: "Example",
			Text: "Visible result", Elements: []Element{{Ref: "field-1", Role: "textbox", Name: "Search"}},
		}
		wrongRevision := withStatus
		wrongRevision.Revision++
		if err := c.Ack(wrongRevision); !errors.Is(err, ErrConflict) {
			t.Fatalf("wrong revision error = %v", err)
		}
		wrongScope := withStatus
		wrongScope.RunID = "other"
		if err := c.Ack(wrongScope); !errors.Is(err, ErrLease) {
			t.Fatalf("wrong run error = %v", err)
		}
		if err := c.Ack(withStatus); err != nil {
			t.Fatal(err)
		}
		if err := c.Ack(withStatus); err != nil {
			t.Fatalf("same acknowledgement did not converge: %v", err)
		}
		for _, output := range []completion{<-first, <-duplicate} {
			if output.err != nil || output.result.Status != Applied || output.result.Snapshot.URL != "https://example.com/" {
				t.Fatalf("result = %+v, %v", output.result, output.err)
			}
			output.result.Snapshot.Elements[0].Ref = "corrupted"
		}
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "observe-1", Kind: Click, Args: Arguments{Ref: "field-1"}}); !errors.Is(err, ErrConflict) {
			t.Fatalf("changed request error = %v", err)
		}
		typeRequest := Request{ActionID: "type-1", Kind: Type, Args: Arguments{Ref: "field-1", Text: "sample query"}}
		typed := executeAsync(t.Context(), b, "ios-1", lease, typeRequest)
		command = next(t, c)
		if command.Request != typeRequest || command.Revision != 2 {
			t.Fatalf("second command = %+v", command)
		}
		b.mu.Lock()
		recordedArgs := b.actions[actionKey{session: lease.SessionID, run: lease.RunID, id: command.ActionID}].command.Args
		b.mu.Unlock()
		if recordedArgs != (Arguments{}) {
			t.Fatal("dispatched command retained its arguments")
		}
		if err := c.Ack(ackFor(command, Applied)); err != nil {
			t.Fatal(err)
		}
		if output := <-typed; output.err != nil || output.result.Status != Applied {
			t.Fatalf("type result = %+v, %v", output.result, output.err)
		}
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "click-2", Kind: Click, Args: Arguments{Ref: "field-1"}}); !errors.Is(err, ErrStale) {
			t.Fatalf("reference was accepted twice: %v", err)
		}
	})
}

func TestCrossOriginReplyRetiresOnlyItsCurrentLease(t *testing.T) {
	for _, kind := range []Kind{Observe, Navigate} {
		t.Run(string(kind), func(t *testing.T) {
			b := New()
			defer b.Close()
			c, lease := grant(t, b, "ios-1", []Kind{kind})
			request := Request{ActionID: "read", Kind: kind}
			want := ErrLease
			if kind == Navigate {
				request.Args.URL = "https://example.com/book"
				want = ErrOutcomeUnknown
			}
			done := executeAsync(t.Context(), b, "ios-1", lease, request)
			ack := ackFor(next(t, c), Applied)
			ack.Snapshot = &Snapshot{URL: "https://another.example.org/", Text: "private"}
			if err := c.Ack(ack); !errors.Is(err, ErrBlocked) {
				t.Fatalf("cross-origin snapshot error = %v", err)
			}
			if result := <-done; !errors.Is(result.err, want) || result.result.Snapshot != nil || b.ActiveLease("ios-1", lease.ID, lease.Scope) {
				t.Fatalf("cross-origin result = %+v", result)
			}
			newLease, err := c.Grant(testScope, "https://another.example.org")
			if err != nil || newLease.ID == lease.ID {
				t.Fatal(newLease, err)
			}
			if err := c.Ack(ack); !errors.Is(err, ErrBlocked) || !b.ActiveLease("ios-1", newLease.ID, lease.Scope) {
				t.Fatal("stale ack affected the new grant", err)
			}
		})
	}
}

func TestLateAcknowledgementCannotEscapeReplacementOrReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		defer b.Close()
		old, lease := grant(t, b, "ios-1", []Kind{Navigate})
		request := Request{ActionID: "navigate-1", Kind: Navigate, Args: Arguments{URL: "https://example.com/read"}}
		running := executeAsync(t.Context(), b, "ios-1", lease, request)
		command := next(t, old)
		alternate, err := b.Register("ios-2", []Kind{Navigate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := alternate.Grant(testScope, "https://example.com"); !errors.Is(err, ErrBusy) {
			t.Fatalf("same run granted twice: %v", err)
		}
		replacement, err := b.Register("ios-1", []Kind{Navigate})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-old.Done():
		default:
			t.Fatal("replacement did not fence the original connection")
		}
		if err := old.Ack(ackFor(command, Applied)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("old connection acknowledgement = %v", err)
		}
		if err := replacement.Ack(ackFor(command, Applied)); !errors.Is(err, ErrLease) {
			t.Fatalf("replacement acknowledgement = %v", err)
		}
		if result := <-running; !errors.Is(result.err, ErrOutcomeUnknown) || result.result.Status != OutcomeUnknown {
			t.Fatalf("interrupt outcome = %+v, %v", result.result, result.err)
		}
		old.Close()
		if !b.Available("ios-1") {
			t.Fatal("closing previous handle removed replacement")
		}
		if result, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, request); result.Status != OutcomeUnknown || !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("uncertain retry = %+v, %v", result, err)
		}
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "different", Kind: Navigate, Args: request.Args}); !errors.Is(err, ErrLease) {
			t.Fatalf("dispatch through retired lease = %v", err)
		}
		newLease, err := alternate.Grant(testScope, "https://example.com")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Execute(t.Context(), "ios-2", newLease.ID, newLease.Scope, request); !errors.Is(err, ErrConflict) {
			t.Fatalf("old action routed to different device = %v", err)
		}
	})
}

func TestExpiryCancellationAndRejectedAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		defer b.Close()
		c, lease := grant(t, b, "ios-1", []Kind{Navigate})
		if duplicate, err := c.Grant(testScope, "https://example.com/"); err != nil || duplicate != lease {
			t.Fatalf("grant retry = %+v, %v", duplicate, err)
		}
		preDispatch, cancel := context.WithCancel(t.Context())
		request := Request{ActionID: "cancelled", Kind: Navigate, Args: Arguments{URL: "https://example.com/read"}}
		cancelled := executeAsync(preDispatch, b, "ios-1", lease, request)
		synctest.Wait()
		cancel()
		if result := <-cancelled; !errors.Is(result.err, context.Canceled) || result.result.Status != Rejected {
			t.Fatalf("pre-delivery cancellation = %+v, %v", result.result, result.err)
		}
		request.ActionID = "rejected"
		rejected := executeAsync(t.Context(), b, "ios-1", lease, request)
		command := next(t, c)
		if command.Revision != 1 {
			t.Fatalf("first sent revision = %d", command.Revision)
		}
		if err := c.Ack(ackFor(command, Rejected)); err != nil {
			t.Fatal(err)
		}
		if result := <-rejected; !errors.Is(result.err, ErrRejected) {
			t.Fatalf("device rejection = %+v, %v", result.result, result.err)
		}
		request.ActionID = "timed-out"
		timedOut := executeAsync(t.Context(), b, "ios-1", lease, request)
		_ = next(t, c)
		time.Sleep(CommandLifetime)
		if result := <-timedOut; !errors.Is(result.err, ErrOutcomeUnknown) {
			t.Fatalf("post-delivery deadline = %+v, %v", result.result, result.err)
		}
		select {
		case <-c.Done():
		default:
			t.Fatal("uncertain timeout left its original socket active")
		}
		c, lease = grant(t, b, "ios-1", []Kind{Navigate})
		time.Sleep(LeaseLifetime)
		request.ActionID = "expired"
		if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, request); !errors.Is(err, ErrLease) {
			t.Fatalf("expired lease error = %v", err)
		}
		if !b.Available("ios-1") {
			t.Fatal("inactive lease expiry disconnected the device")
		}
		if fresh, err := c.Grant(testScope, "https://example.com"); err != nil || fresh.ID == lease.ID {
			t.Fatalf("new grant = %+v, %v", fresh, err)
		}
	})
}

func TestRejectsUnapprovedOriginsAndUnsupportedCommands(t *testing.T) {
	b := New()
	defer b.Close()
	if _, err := b.Register("ios-1", []Kind{"eval"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("arbitrary capability error = %v", err)
	}
	c, lease := grant(t, b, "ios-1", []Kind{Navigate})
	if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "observe-1", Kind: Observe}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported command error = %v", err)
	}
	for _, raw := range []string{
		"https://example.org/", "https://user:secret@example.com/", "https://example.com:444/",
		"https://example.com\\@example.org/", "https://example.com/\n", "https://127.1/",
		"https://example.0x7F/", "https://app.local/", "http://example.com/",
		"file:///etc/passwd", "javascript:void(0)",
	} {
		_, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "blocked", Kind: Navigate, Args: Arguments{URL: raw}})
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("URL %q error = %v", raw, err)
		}
	}
	if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "script", Kind: "eval"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown command error = %v", err)
	}
	if _, err := b.Execute(t.Context(), "ios-1", lease.ID, lease.Scope, Request{ActionID: "long", Kind: Type, Args: Arguments{Ref: "input", Text: strings.Repeat("x", maxInputBytes+1)}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize command error = %v", err)
	}
	if err := b.Revoke("ios-2", lease.ID, lease.Scope); !errors.Is(err, ErrLease) {
		t.Fatalf("foreign revoke error = %v", err)
	}
	if err := c.Revoke(lease.ID); err != nil {
		t.Fatalf("own revoke error = %v", err)
	}
	if err := c.Revoke(lease.ID); err != nil || !b.Available("ios-1") {
		t.Fatalf("revoke retry or availability: %v", err)
	}
}

func TestBoundedConnectionsLeasesAndCommandHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		defer b.Close()
		c, lease := grant(t, b, "ios-0", []Kind{Navigate})
		for i := 1; i < maxConnections; i++ {
			if _, err := b.Register("ios-"+strconv.Itoa(i), []Kind{Navigate}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := b.Register("overflow", []Kind{Navigate}); !errors.Is(err, ErrCapacity) {
			t.Fatalf("connection overflow = %v", err)
		}
		request := Request{Kind: Navigate, Args: Arguments{URL: "https://example.com/"}}
		for i := 0; i < maxActions; i++ {
			request.ActionID = "action-" + strconv.Itoa(i)
			done := executeAsync(t.Context(), b, "ios-0", lease, request)
			if err := c.Ack(ackFor(next(t, c), Applied)); err != nil {
				t.Fatal(err)
			}
			if output := <-done; output.err != nil {
				t.Fatal(output.err)
			}
		}
		last := request
		request.ActionID = "overflow"
		if _, err := b.Execute(t.Context(), "ios-0", lease.ID, lease.Scope, request); !errors.Is(err, ErrCapacity) {
			t.Fatalf("action history overflow = %v", err)
		}
		if output, err := b.Execute(t.Context(), "ios-0", lease.ID, lease.Scope, last); err != nil || output.Status != Applied {
			t.Fatalf("last acknowledgement lost at capacity: %+v, %v", output, err)
		}
		if err := c.Revoke(lease.ID); err != nil {
			t.Fatal(err)
		}
		for i := 1; i < maxLeases; i++ {
			created, err := c.Grant(testScope, "https://example.com")
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Revoke(created.ID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.Grant(testScope, "https://example.com"); !errors.Is(err, ErrCapacity) {
			t.Fatalf("lease history overflow = %v", err)
		}
		time.Sleep(LeaseLifetime + retryLifetime)
		if _, err := c.Grant(testScope, "https://example.com"); err != nil {
			t.Fatalf("aged receipts held all capacity: %v", err)
		}
	})
}
