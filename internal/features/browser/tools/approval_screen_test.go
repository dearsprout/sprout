package tools

import (
	"strings"
	"testing"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/dom"
)

func TestScreenOnlyAndBoundOperation(t *testing.T) {
	target := dom.PreparedTarget{Signature: "signed", Evidence: dom.ActionEvidence{Text: "发布动态", Visible: true, Classification: "sensitive", Reason: "sensitive_control_or_effect"}}
	for _, text := range []string{"支付", "Pay now", "Change account", "修改密码", ""} {
		e := target.Evidence
		e.Text = text
		if !screenTarget(target, e) {
			t.Fatal(text)
		}
	}
	if !screenTarget(target, dom.ActionEvidence{Visible: true, Classification: "review", Reason: "unrecognized_script_control", Text: "继续"}) || screenTarget(target, target.Evidence) {
		t.Fatal("wrong screen policy")
	}
	action := p.Action{Sensitive: true, Origin: "https://example.org", Targets: []dom.PreparedTarget{target}}
	describeBatch(&action, []b.Step{{Kind: "fill", Text: "公园见 password=HIDDEN"}})
	if action.ScreenOnly || !strings.Contains(action.Operation, "发布动态") || !strings.Contains(action.Operation, "公园见") || strings.Contains(action.Operation, "HIDDEN") {
		t.Fatal(action.Operation)
	}
	describeBatch(&action, []b.Step{{Kind: "fill"}, {Kind: "click"}})
	if !action.ScreenOnly {
		t.Fatal("unidentified second target")
	}
}
