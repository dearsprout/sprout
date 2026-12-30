//go:build darwin || linux

package host

import (
	"strings"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

func TestPromptWithoutNewlineIsPublishedMasked(t *testing.T) {
	m := &Manager{}
	p := &process{cancel: func() {}, changed: make(chan struct{}), r: record{Result: execcontract.Result{Status: "running"}}}
	w := outputWriter{m: m, p: p}
	_, _ = w.Write([]byte("ghp_012345"))
	_, _ = w.Write([]byte("6789abcdef Continue? [y/N]"))
	m.mu.Lock()
	early := string(p.r.Output)
	m.mu.Unlock()
	if early != "" {
		t.Fatalf("published an unfinished line: %q", early)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		got := string(p.r.StdoutBytes)
		m.mu.Unlock()
		if got != "" {
			if got != "[redacted] Continue? [y/N]" || strings.Contains(got, "ghp_") {
				t.Fatalf("got %q", got)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("prompt never appeared")
}
