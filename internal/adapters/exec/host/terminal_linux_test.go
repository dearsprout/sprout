//go:build linux

package host

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func terminalReady(t *testing.T, m *Manager, o hostport.Owner, id string) {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		l, e := m.Log(o, id, 0, 100)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(strings.Join(l.Lines, "\n"), "READY") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("terminal did not become ready")
}

func TestLinuxTerminalInputAndDrain(t *testing.T) {
	m, _, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "test -t 0 && test -t 1 && test -t 2 || exit 9; stty -echo; printf 'READY\\n'; read line; printf 'VALUE=%s\\n' \"$line\"; printf 'FINAL\\n' >&2", PTY: true, Background: true})
	if e != nil {
		t.Fatal(e)
	}
	terminalReady(t, m, o, r.SessionID)
	w, e := m.Write(t.Context(), o, r.SessionID, "text", "hello", false)
	if e != nil || w.BytesWritten != 5 {
		t.Fatal(w, e)
	}
	if _, e = m.SendKeys(t.Context(), o, r.SessionID, "keys", []string{"enter"}, false); e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if r.Status != "completed" || !strings.Contains(r.Stdout, "VALUE=hello\r\nFINAL\r\n") || r.Stderr != "" {
		t.Fatalf("%+v", r)
	}
}

func TestLinuxTerminalControlAndPendingContracts(t *testing.T) {
	m, _, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "stty -echo; trap 'printf INTERRUPTED; exit 0' INT; printf READY; while :; do sleep 1; done", PTY: true, Background: true})
	if e != nil {
		t.Fatal(e)
	}
	terminalReady(t, m, o, r.SessionID)
	if _, e = m.SendKeys(t.Context(), o, r.SessionID, "bad", []string{"enter", "unsupported"}, false); !errors.Is(e, execcontract.ErrInvalid) {
		t.Fatal(e)
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "unsupported-eof", "", true); !errors.Is(e, execcontract.ErrInvalid) {
		t.Fatal(e)
	}
	if _, e = m.SendKeys(t.Context(), o, r.SessionID, "interrupt", []string{"c-c"}, false); e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if !strings.Contains(r.Stdout, "INTERRUPTED") || r.Status != "completed" {
		t.Fatalf("%+v", r)
	}
	o.ActionID = "literal-pty"
	empty := ""
	if _, e = m.Exec(t.Context(), o, hostport.Request{Command: "cat", PTY: true, Stdin: &empty}); !errors.Is(e, execcontract.ErrInvalid) {
		t.Fatal(e)
	}
}

func TestLinuxTerminalEOFKeyAndRestart(t *testing.T) {
	m, cfg, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "stty -echo; printf 'READY\\n'; cat; printf FINISHED", PTY: true, Background: true})
	if e != nil {
		t.Fatal(e)
	}
	terminalReady(t, m, o, r.SessionID)
	if _, e = m.Write(t.Context(), o, r.SessionID, "line", "a line\n", false); e != nil {
		t.Fatal(e)
	}
	if _, e = m.SendKeys(t.Context(), o, r.SessionID, "eof", []string{"c-d"}, false); e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if r.Status != "completed" || !strings.Contains(r.Stdout, "a line\r\nFINISHED") {
		t.Fatal(r)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if len(m.Completions(o)) != 1 {
		t.Fatal("PTY completion did not persist")
	}
}

func TestLinuxTmpfsCapacity(t *testing.T) {
	m, _, o := testManager(t)
	m.cfg.TmpBytes = 1 << 20
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "dd if=/dev/zero of=/tmp/bounded bs=1048576 count=2 2>/dev/null", YieldMS: intp(2000)})
	if e != nil || r.Status != "failed" {
		t.Fatal(r, e)
	}
}

func TestLinuxCallerThreadRetirement(t *testing.T) {
	m, _, o := testManager(t)
	type reply struct {
		r   execcontract.Result
		e   error
		tid int
	}
	ready := make(chan reply, 1)
	var worker func()
	worker = func() {
		// Intentionally omit UnlockOSThread: Go retires this caller thread
		// when the goroutine returns. That must not end an owned background job.
		runtime.LockOSThread()
		tid := syscall.Gettid()
		if tid == os.Getpid() {
			// Linux retains the process leader until the whole group exits.
			// Keep it occupied and run this probe on a non-leader thread.
			defer runtime.UnlockOSThread()
			done := make(chan struct{})
			go func() { worker(); close(done) }()
			<-done
			return
		}
		r, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf READY; sleep 2; printf FINISHED", Background: true})
		if e == nil {
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				l, err := m.Log(o, r.SessionID, 0, 10)
				if err != nil {
					e = err
					break
				}
				if strings.Contains(l.Tail, "READY") {
					break
				}
				time.Sleep(time.Millisecond)
			}
		}
		ready <- reply{r, e, tid}
	}
	go worker()
	v := <-ready
	if v.e != nil {
		t.Fatal(v.e)
	}
	deadline := time.Now().Add(time.Second)
	for {
		_, e := os.Stat(fmt.Sprintf("/proc/self/task/%d", v.tid))
		if os.IsNotExist(e) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("caller OS thread did not retire; invalid probe")
		}
		time.Sleep(time.Millisecond)
	}
	r := await(t, m, o, v.r.SessionID)
	if r.Status != "completed" || r.Stdout != "READYFINISHED" {
		t.Fatalf("caller thread ended owned job: %+v", r)
	}
}
