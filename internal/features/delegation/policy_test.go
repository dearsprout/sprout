package delegation

import (
	"errors"
	"strings"
	"testing"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestSendRedirectsSpecializedRolesWithoutGrantingInput(t *testing.T) {
	parent := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "chat"}}
	child := workdata.Work{Submission: workdata.Submission{Kind: "subagent", SessionID: "chat", DelegationDepth: 1}}
	p := Policy{}
	unassigned := child
	unassigned.DelegationDepth = 0
	if p.Owns(parent, unassigned) || p.InputAllowed(parent, unassigned) == nil {
		t.Fatal("missing depth granted access to a task")
	}
	if err := p.SendAllowed(parent, child); err != nil {
		t.Fatal(err)
	}
	child.DelegationRole = workdata.DelegationAppBuilder
	if err := p.InputAllowed(parent, child); err != nil {
		t.Fatal(err)
	}
	for role, name := range map[string]string{
		workdata.DelegationBrowser:        "browser.browse",
		workdata.DelegationPublicResearch: "browser.research",
	} {
		child.DelegationRole = role
		err := p.SendAllowed(parent, child)
		var input tool.InputError
		if !errors.As(err, &input) || !strings.Contains(err.Error(), name) || p.InputAllowed(parent, child) == nil {
			t.Fatalf("role %s, send error %v", role, err)
		}
	}
}
