//go:build linux

package host

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func TestWireIndependentLinuxMergedOutput(t *testing.T) {
	m, cfg, o := resourceManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 32})
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf '中'; sleep 0.03; printf '错' >&2; sleep 0.03; printf '\\000尾'", YieldMS: intp(2000)})
	if e != nil {
		t.Fatal(e)
	}
	if r.Status != "completed" || r.Stdout != "中\x00尾" || r.Stderr != "错" || r.OutputTail == nil || *r.OutputTail != "中错\x00尾" || r.OutputChars == nil || *r.OutputChars != 4 || r.CoreDumped == nil || *r.CoreDumped || r.SignalNumber != nil {
		t.Fatalf("unexpected actual metadata: %+v tail=%v", r, r.OutputTail)
	}
	before, _ := json.Marshal(r)
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	after, e := m.Outcome(o)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(after)
	if string(raw) != string(before) {
		t.Fatalf("reopen changed: %s -> %s", before, raw)
	}
}

func TestWireIndependentLinuxTerminalSignals(t *testing.T) {
	m, _, o := resourceManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 32})
	for _, signal := range []struct {
		name   string
		number int
	}{{"TERM", 15}, {"KILL", 9}, {"USR1", 10}} {
		t.Run(signal.name, func(t *testing.T) {
			owner := o
			owner.ActionID = signal.name
			r, e := m.Exec(t.Context(), owner, hostport.Request{Command: "kill -" + signal.name + " $$", YieldMS: intp(2000)})
			if e != nil {
				t.Fatal(e)
			}
			if r.Status != "failed" || r.SignalNumber == nil || *r.SignalNumber != signal.number || r.CoreDumped == nil || *r.CoreDumped {
				t.Fatalf("signal observed %+v exitCode=%v", r, *r.ExitCode)
			}
		})
	}
	for _, code := range []int{137, 138, 143} {
		t.Run("normal-exit-"+strconv.Itoa(code), func(t *testing.T) {
			owner := o
			owner.ActionID = "normal-exit-" + strconv.Itoa(code)
			r, e := m.Exec(t.Context(), owner, hostport.Request{Command: "exit " + strconv.Itoa(code), YieldMS: intp(2000)})
			if e != nil {
				t.Fatal(e)
			}
			if r.SignalNumber != nil || r.ExitCode == nil || *r.ExitCode != code {
				t.Fatalf("ordinary exit misclassified as signal %+v", r)
			}
		})
	}

}

func TestWireIndependentLinuxUTF8TailBound(t *testing.T) {
	m, _, o := resourceManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 32})
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "i=0; while test $i -lt 15000; do printf '🙂'; i=$((i+1)); done; printf '尾' >&2", YieldMS: intp(4000)})
	if e != nil {
		t.Fatal(e)
	}
	if r.Status != "completed" || r.OutputChars == nil || *r.OutputChars != 15001 || r.OutputTail == nil || len(*r.OutputTail) > 4096 || !utf8.ValidString(*r.OutputTail) || !strings.HasSuffix(*r.OutputTail, "尾") || r.Truncated {
		t.Fatalf("tail observation wrong %+v", r)
	}
}

func TestWireIndependentLinuxPrivateStatusChannel(t *testing.T) {
	m, _, o := resourceManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 32})
	for _, pty := range []bool{false, true} {
		t.Run(map[bool]string{false: "pipe", true: "pty"}[pty], func(t *testing.T) {
			owner := o
			owner.ActionID = "fd-" + strconv.FormatBool(pty)
			command := "if test -e /proc/$$/fd/3; then echo leaked-fd; exit 91; fi; if (printf forged > /proc/$PPID/fd/3) 2>/dev/null; then echo forged-parent-fd; exit 92; fi; for f in /proc/[0-9]*/fd/3; do if (printf forged > \"$f\") 2>/dev/null; then echo forged-namespace-fd; exit 93; fi; done; printf private-channel-ok; exit 143"
			r, e := m.Exec(t.Context(), owner, hostport.Request{Command: command, PTY: pty, YieldMS: intp(2000)})
			if e != nil {
				t.Fatal(e)
			}
			if r.ExitCode == nil || *r.ExitCode != 143 || r.SignalNumber != nil || r.Stdout != "private-channel-ok" {
				t.Fatalf("status channel exposed or normal status changed %+v", r)
			}
			owner.ActionID = "signal-" + strconv.FormatBool(pty)
			r, e = m.Exec(t.Context(), owner, hostport.Request{Command: "kill -TERM $$", PTY: pty, YieldMS: intp(2000)})
			if e != nil {
				t.Fatal(e)
			}
			if r.SignalNumber == nil || *r.SignalNumber != 15 || r.ExitCode != nil || r.CoreDumped == nil || *r.CoreDumped {
				t.Fatalf("terminal signal observation wrong %+v", r)
			}
		})
	}
	o.ActionID = "kill-supervisor"
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "kill -KILL $PPID; exit 0", YieldMS: intp(2000)})
	if e != nil {
		t.Fatal(e)
	}
	if r.Status != "failed" || r.FailureKind != "outcome_unknown" || r.SignalNumber != nil || r.CoreDumped != nil || r.ExitCode != nil {
		t.Fatalf("missing report fabricated certainty %+v", r)
	}
	o.ActionID = "abrt"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "ulimit -c 0; kill -ABRT $$", YieldMS: intp(2000)})
	if e != nil {
		t.Fatal(e)
	}
	if r.SignalNumber == nil || *r.SignalNumber != 6 || r.CoreDumped == nil || r.ExitCode != nil {
		t.Fatalf("ABRT observation missing %+v", r)
	}
	t.Logf("ABRT actual coreDumped=%v", *r.CoreDumped)
}
