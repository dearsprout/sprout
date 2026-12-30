package grounding

import (
	"context"
	"testing"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type fakeModel struct{ t *testing.T }

func (f fakeModel) Complete(ctx context.Context, r observation.Task) (llm.Response, error) {
	if _, ok := ctx.Deadline(); !ok {
		f.t.Fatal("unbounded inference")
	}
	if len(r.Proposals) > 0 || r.Model != "vision" || len(r.Input) != 2 || len(r.Input[1].Images) != 1 || r.Prompt == "" {
		f.t.Fatalf("invalid grounding request: model=%s", r.Model)
	}
	return llm.Response{Message: llm.Text("assistant", `{"status":"ok","x":123,"y":456}`)}, nil
}
func TestGroundingProtocol(t *testing.T) {
	got, err := Bind(fakeModel{t}.Complete, "vision")(t.Context(), media.ModelImage{}, "蓝色搜索按钮")
	if err != nil || got.X != 123 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, s := range []string{`{"status":"ok","x":1}`, `{"status":"ok","x":-1,"y":0}`, `{"status":"ok","x":1.2,"y":0}`, `{"status":"ok","x":1,"y":0,"click":true}`, `{"status":"ambiguous","x":1}`, `{"status":"ok","x":1,"y":0} {}`, "```json\n{}\n```"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for _, status := range []string{"not_visible", "ambiguous", "unsupported"} {
		got, err := Parse(`{"status":"` + status + `"}`)
		if err != nil || got.Status != status {
			t.Fatal(got, err)
		}
	}
	if _, err := Bind(nil, "")(t.Context(), media.ModelImage{}, ""); err != browser.ErrUnsupported {
		t.Fatal(err)
	}
}
