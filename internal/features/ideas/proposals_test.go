package ideas

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"errors"

	"strings"
	"testing"
)

func preparedFixture() ideasdata.Proposal {
	return ideasdata.Proposal{Key: "camera-comparison", Detail: ideasdata.Detail{
		Summary: ideasdata.Summary{Category: "生活规划", Title: "镜头选择对比", Summary: "按已有需求整理的可编辑对比。", Kind: chatdata.SessionApp},
		Preview: ideasdata.Preview{Title: "查看对比文档", Description: "打开已准备的对比表和检查清单。"},
		Items: []ideasdata.Item{{ID: "comparison", Title: "对比表", Summary: "比较现有候选。", Selectable: true},
			{ID: "checklist", Title: "检查清单", Summary: "试拍时逐项检查。", Selectable: true}},
	}, Sections: map[string]string{"comparison": "| 候选 | 用途 |\n| --- | --- |\n| A | 人像 |", "checklist": "- [ ] 检查近距离对焦"}, EvidenceMessageIDs: []string{"message-1"}}
}

func TestPreparedIdeaValidationAndSelection(t *testing.T) {
	p := preparedFixture()
	if err := ValidateProposals([]ideasdata.Proposal{p}); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildPrepared(p.Detail, p.Sections, ideasdata.ExecuteInput{Mode: ideasdata.SelectedItems, ItemIDs: []string{"checklist"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.FileBody, "检查近距离对焦") || strings.Contains(plan.FileBody, "| 候选") || plan.Brief != nil {
		t.Fatalf("wrong selected document: %+v", plan)
	}
	for _, mutate := range []func(*ideasdata.Proposal){
		func(p *ideasdata.Proposal) { p.Detail.Category = "" },
		func(p *ideasdata.Proposal) { p.Detail.Category = "学" },
		func(p *ideasdata.Proposal) { p.Detail.Category = "这是七个汉字啊" },
		func(p *ideasdata.Proposal) { p.Detail.Category = "3C设备" },
		func(p *ideasdata.Proposal) { p.Detail.ID = "model-controlled-id" },
		func(p *ideasdata.Proposal) { p.Key = "../escape" },
		func(p *ideasdata.Proposal) { p.Detail.Kind = chatdata.SessionChat },
		func(p *ideasdata.Proposal) { p.Detail.Items[1].ID = p.Detail.Items[0].ID },
		func(p *ideasdata.Proposal) { p.Detail.Items[0].Selectable = false },
		func(p *ideasdata.Proposal) { p.Detail.Items = append(p.Detail.Items, make([]ideasdata.Item, 5)...) },
		func(p *ideasdata.Proposal) { delete(p.Sections, "comparison") },
		func(p *ideasdata.Proposal) { p.Sections["extra"] = "extra" },
		func(p *ideasdata.Proposal) { p.Sections["comparison"] = " \n " },
		func(p *ideasdata.Proposal) { p.Sections["comparison"] = strings.Repeat("a", 24001) },
		func(p *ideasdata.Proposal) { p.EvidenceMessageIDs = nil },
		func(p *ideasdata.Proposal) { p.EvidenceMessageIDs = []string{"same", "same"} },
	} {
		bad := preparedFixture()
		mutate(&bad)
		if err := ValidateProposals([]ideasdata.Proposal{bad}); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("accepted invalid proposal: %+v, %v", bad, err)
		}
	}
	if err := ValidateProposals([]ideasdata.Proposal{p, p}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal("accepted duplicate key")
	}
	if err := ValidateProposals(make([]ideasdata.Proposal, 4)); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal("accepted oversized batch")
	}
	if _, err := BuildPrepared(p.Detail, p.Sections, ideasdata.ExecuteInput{Mode: ideasdata.SelectedItems, ItemIDs: []string{"missing"}}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal("accepted missing section")
	}
}
