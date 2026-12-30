package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func testProtocol(t *testing.T, handle func(frame) error) (*protocol, *bufio.Reader, *os.File) {
	t.Helper()
	p := &protocol{}
	commands, replies := startTestProtocol(t, p, handle)
	return p, commands, replies
}

func startTestProtocol(t *testing.T, p *protocol, handle func(frame) error) (*bufio.Reader, *os.File) {
	t.Helper()
	peerRead, input, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peerRead.Close() })
	t.Cleanup(func() { _ = input.Close() })
	output, peerWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peerWrite.Close() })
	t.Cleanup(func() { _ = output.Close() })
	p.in, p.out, p.reader, p.handleFrame = input, output, bufio.NewReader(output), handle
	p.start()
	t.Cleanup(func() {
		p.stop(browsercontract.ErrUnavailable, "closed")
		<-p.readerDone
	})
	if err := peerRead.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return bufio.NewReader(peerRead), peerWrite
}

func receiveCDPCommand(t *testing.T, peer *bufio.Reader) command {
	t.Helper()
	data, err := peer.ReadSlice(0)
	if err != nil {
		t.Fatal(err)
	}
	var cmd command
	if err := json.Unmarshal(data[:len(data)-1], &cmd); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func sendCDPFrame(t *testing.T, peer *os.File, payload any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write(append(data, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestProtocolDispatchesEventsAndReplies(t *testing.T) {
	var events []string
	p, peer, replies := testProtocol(t, func(f frame) error {
		if f.Method != "" {
			events = append(events, f.Method)
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	call := func(ctx context.Context, method string) <-chan error {
		result := make(chan error, 1)
		go func() { result <- p.call(ctx, method, "session", nil, nil) }()
		return result
	}
	oldCtx, abandon := context.WithCancel(ctx)
	defer abandon()
	old := call(oldCtx, "Old")
	first := receiveCDPCommand(t, peer)
	abandon()
	if err := <-old; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
	second := call(ctx, "Second")
	secondCommand := receiveCDPCommand(t, peer)
	third := call(ctx, "Third")
	thirdCommand := receiveCDPCommand(t, peer)
	sendCDPFrame(t, replies, map[string]any{"method": "FirstEvent"})
	sendCDPFrame(t, replies, map[string]any{"id": first.ID})
	sendCDPFrame(t, replies, map[string]any{"id": thirdCommand.ID})
	if err := <-third; err != nil {
		t.Fatal(err)
	}
	sendCDPFrame(t, replies, map[string]any{"method": "SecondEvent"})
	sendCDPFrame(t, replies, map[string]any{"id": secondCommand.ID})
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0] != "FirstEvent" || events[1] != "SecondEvent" {
		t.Fatalf("events were not handled in pipe order: %v", events)
	}
	pending := call(ctx, "Pending")
	_ = receiveCDPCommand(t, peer)
	p.stop(browsercontract.ErrUnavailable, "closed")
	if err := <-pending; !errors.Is(err, browsercontract.ErrUnavailable) {
		t.Fatalf("in flight at close: %v", err)
	}
	select {
	case <-p.readerDone:
	case <-ctx.Done():
		t.Fatal("CDP reader did not stop")
	}
}

func TestProtocolWriteDeadlineClosesPipe(t *testing.T) {
	p, _, _ := testProtocol(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	// With no reader, this cannot complete a NUL-terminated frame.
	err := p.call(ctx, "Blocked", "", strings.Repeat("x", 1<<20), nil)
	if !errors.Is(err, browsercontract.ErrUnavailable) {
		t.Fatalf("blocked write = %v", err)
	}
	select {
	case <-p.readerDone:
	case <-time.After(time.Second):
		t.Fatal("CDP reader did not stop after a partial write")
	}
}

func TestProtocolReadDeadlineClosesPartialFrame(t *testing.T) {
	t.Parallel()
	p, _, replies := testProtocol(t, nil)
	if _, err := replies.WriteString(`{"id":`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.readerDone:
		if !errors.Is(p.err(), browsercontract.ErrUnavailable) || p.stopReason != "frame_timeout" {
			t.Fatalf("partial reply terminated with %v", p.err())
		}
	case <-time.After(cdpFrameTimeout + 2*time.Second):
		t.Fatal("partial reply did not time out")
	}
}

func TestProtocolDrainsOversizedFrameAndKeepsNextReply(t *testing.T) {
	p, peer, replies := testProtocol(t, nil)
	done := make(chan error, 1)
	go func() { done <- p.call(t.Context(), "Large", "", nil, nil) }()
	cmd := receiveCDPCommand(t, peer)
	sendCDPFrame(t, replies, map[string]any{"id": cmd.ID, "result": strings.Repeat("x", maxProtocolFrame)})
	select {
	case err := <-done:
		if err == nil || errors.Is(err, browsercontract.ErrUnavailable) {
			t.Fatalf("oversized command = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("oversized reply left its waiter hanging")
	}
	go func() { done <- p.call(t.Context(), "Small", "", nil, nil) }()
	cmd = receiveCDPCommand(t, peer)
	sendCDPFrame(t, replies, map[string]any{"id": cmd.ID, "result": true})
	if err := <-done; err != nil {
		t.Fatalf("reply after oversized frame = %v", err)
	}
}

func TestProtocolTimeoutBeforeFirstByteKeepsPipe(t *testing.T) {
	p, peer, _ := testProtocol(t, nil)
	// Fill the actual pipe without starting a command. A small ACK must time
	// out before its first byte, unlike the partial write test above.
	var filled int64
	for _, size := range []int{4096, 1} {
		if err := p.in.SetWriteDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		data := make([]byte, size)
		for {
			n, err := p.in.Write(data)
			filled += int64(n)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.write(ctx, "Page.screencastFrameAck", "page", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("zero-byte write = %v", err)
	}
	if _, err := io.CopyN(io.Discard, peer, filled); err != nil {
		t.Fatal(err)
	}
	if _, err := p.send("Next", "", nil); err != nil {
		t.Fatal(err)
	}
	if next := receiveCDPCommand(t, peer); next.Method != "Next" {
		t.Fatalf("unexpected command after timeout: %s", next.Method)
	}
}

func TestScreencastAckTimeoutDoesNotStopReader(t *testing.T) {
	e := &engine{}
	e.documents = newDocumentGuard(&e.pipe)
	seen := make(chan struct{})
	peer, replies := startTestProtocol(t, &e.pipe, func(f frame) error {
		if f.Method == "AfterFrame" {
			close(seen)
			return nil
		}
		return e.handleCDPFrame(f)
	})
	e.pipe.writes <- struct{}{}
	sendCDPFrame(t, replies, map[string]any{"method": "Page.screencastFrame", "sessionId": "page", "params": map[string]int{"sessionId": 7}})
	sendCDPFrame(t, replies, map[string]any{"method": "AfterFrame"})
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("ACK blocked the only CDP reader")
	}
	time.Sleep(cdpWriteTimeout + 100*time.Millisecond)
	<-e.pipe.writes
	if cmd := receiveCDPCommand(t, peer); cmd.Method != "Page.screencastFrameAck" || cmd.Session != "page" {
		t.Fatalf("lost ACK after write pressure: %+v", cmd)
	}
}

func TestProtocolStopDiagnostics(t *testing.T) {
	for _, tc := range []struct{ name, data, reason string }{
		{"EOF", "", "eof"},
		{"invalid JSON", "malformed\x00", "invalid_json"},
		{"handler", "{}\x00", "handle_frame_action_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, replies := testProtocol(t, func(frame) error { return errors.New("private page data") })
			if _, err := replies.WriteString(tc.data); err != nil {
				t.Fatal(err)
			}
			_ = replies.Close()
			<-p.readerDone
			if p.stopReason != tc.reason {
				t.Fatalf("stop reason = %q, want %q", p.stopReason, tc.reason)
			}
		})
	}
}
