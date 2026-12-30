package ideas

import (
	"strings"
	"testing"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

func TestContractBuildTextLimits(t *testing.T) {
	limits := preparationLimits()
	for _, test := range []struct {
		name, kind string
		limit      int
		set        func(*ideasdata.Proposal, string)
	}{
		{"markdown section bytes", "markdown", limits["markdown"].(map[string]int)["sectionBytes"], func(p *ideasdata.Proposal, s string) { p.Sections["comparison"] = s }},
		{"static item bytes", StaticBuild, limits["materials"].(map[string]int)["itemBytes"], func(p *ideasdata.Proposal, s string) { p.Build.Materials["comparison"] = s }},
		{"dynamic title runes", DynamicBuild, limits["materials"].(map[string]int)["titleRunes"], func(p *ideasdata.Proposal, s string) { p.Detail.Title = s }},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, size := range []int{test.limit, test.limit + 1} {
				p := typedFixture(test.kind)
				if test.kind == "markdown" {
					p = preparedFixture()
				}
				test.set(&p, strings.Repeat("x", size))
				err := validateProposalContent(p.Detail, p.Sections, p.Build)
				if valid := err == nil; valid != (size == test.limit) {
					t.Fatalf("size %d accepted=%v: %v", size, valid, err)
				}
			}
		})
	}
	p := preparedFixture()
	p.Detail.Title = strings.Repeat("界", 80) // 240 UTF-8 bytes, not 240 characters.
	if err := validateProposalContent(p.Detail, p.Sections, nil); err != nil {
		t.Fatal(err)
	}
	p.Detail.Title += "界"
	if validateProposalContent(p.Detail, p.Sections, nil) == nil {
		t.Fatal("detail byte bound ignored")
	}
}
