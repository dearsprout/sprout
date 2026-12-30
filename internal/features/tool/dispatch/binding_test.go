package dispatch

import (
	"testing"
	"time"
)

func TestApprovalHookTimeout(t *testing.T) {
	for _, runtime := range []string{"", "builtin"} {
		if got := approvalHookTimeout(runtime); got != 26*time.Second {
			t.Fatalf("%q hook changed to %v", runtime, got)
		}
	}
	if got := approvalHookTimeout("remote"); got < 7*time.Second+30*time.Second+time.Second {
		t.Fatalf("hook %v cuts off external review after voice hangup", got)
	}
}
