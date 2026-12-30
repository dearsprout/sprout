package tools

import (
	"context"
	"strings"
	"testing"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestGroundingRequiresVision(t *testing.T) {
	calls := 0
	tools := Tools{ModelImageInput: func(model string) bool { return model == "v/vision" }, BrowserGrounding: func(_ context.Context, q observation.Task) (llm.Response, error) {
		calls++
		if q.Model != "v/vision" || len(q.Input[1].Images) != 1 {
			t.Fatal("wrong route")
		}
		return llm.Response{Message: llm.Text("assistant", `{"status":"not_visible"}`)}, nil
	}}
	if tools.ground(workdata.Work{Submission: workdata.Submission{Model: "v/text"}}) != nil || !strings.Contains(browserToolError(browser.ErrUnsupported).Error(), "view=text") {
		t.Fatal("no text fallback")
	}
	w := workdata.Work{Submission: workdata.Submission{Model: "v/vision", DelegationRole: workdata.DelegationBrowser}, VisionBinding: workdata.VisionBinding{BrowserImageModel: "v/vision"}}
	tools.ModelImageInput = nil
	if _, err := tools.ground(w)(t.Context(), media.ModelImage{}, "target"); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}
