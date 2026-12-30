package ideas

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func typedFixture(kind string) ideasdata.Proposal {
	p := preparedFixture()
	p.Sections = nil
	p.Detail.Title = "我的工具"
	p.Detail.Items = p.Detail.Items[:1]
	p.Build = &ideasdata.BuildSpec{Version: 1, Kind: kind}
	switch kind {
	case StaticBuild, DynamicBuild:
		p.Build.Materials = map[string]string{"comparison": "两种方案及各自限制"}
	}
	return p
}

func TestIdeaBriefSelection(t *testing.T) {
	for _, kind := range []string{StaticBuild, DynamicBuild} {
		p := typedFixture(kind)
		p.Detail.Items = append(p.Detail.Items, ideasdata.Item{ID: "second", Title: "选择项", Summary: "选择项说明", Selectable: true})
		p.Build.Materials["second"] = "仅选中的资料"
		plan, err := PrepareBuild(t.Context(), p.Detail, nil, p.Build, ideasdata.ExecuteInput{Mode: ideasdata.SelectedItems, ItemIDs: []string{"second"}})
		if err != nil || plan.Brief == nil {
			t.Fatal(err)
		}
		b := plan.Brief
		if b.Kind != strings.TrimSuffix(kind, "_page") || b.Title != p.Detail.Title || !strings.Contains(b.Materials, "仅选中的资料") || strings.Contains(b.Materials, "两种方案") {
			t.Fatal(b)
		}
		for _, want := range []string{p.Detail.Summary.Summary, p.Detail.Preview.Description, "选择项", "选择项说明"} {
			if !strings.Contains(b.Request, want) {
				t.Fatal(b.Request)
			}
		}
		delete(p.Build.Materials, "comparison")
		if ValidateProposals([]ideasdata.Proposal{p}) == nil {
			t.Fatal("missing source accepted")
		}
	}
}

func TestIdeaBriefRejectsExecutablePayloads(t *testing.T) {
	for _, raw := range []string{`{"kind":"dynamic_page","dynamic":{"program":"return {}"}}`, `{"kind":"static_page","materials":{},"capabilities":[]}`, `{"kind":"dynamic_page","sendMail":true}`} {
		var b ideasdata.BuildSpec
		if json.Unmarshal([]byte(raw), &b) == nil {
			t.Fatal("unrecognized fields accepted")
		}
	}
	if len(Capabilities()) != 3 || !strings.Contains(PreparationContract(context.Background()), "materials") {
		t.Fatal("missing brief contract")
	}
}

func TestIdeaMemoryEvidenceShape(t *testing.T) {
	p := typedFixture(DynamicBuild)
	p.EvidenceMessageIDs = nil
	p.EvidenceContext = &ideasdata.ContextEvidence{Version: strings.Repeat("a", 64), Quote: "喜欢记录阅读进度。"}
	if err := ValidateProposals([]ideasdata.Proposal{p}); err != nil {
		t.Fatal(err)
	}
	for _, evidence := range []*ideasdata.ContextEvidence{nil,
		{Version: strings.Repeat("A", 64), Quote: "有效引文"},
		{Version: "old", Quote: "有效引文"},
		{Version: strings.Repeat("a", 64), Quote: " \n "},
		{Version: strings.Repeat("a", 64), Quote: strings.Repeat("x", 2049)},
	} {
		p.EvidenceContext = evidence
		if err := ValidateProposals([]ideasdata.Proposal{p}); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("invalid memory provenance accepted: %+v %v", evidence, err)
		}
	}
}
