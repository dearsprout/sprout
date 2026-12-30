package daily

import (
	"slices"
	"testing"

	ideas "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestIdeaCategories(t *testing.T) {
	p := data.Packet{Ideas: []ideas.Summary{{Category: "学习成长"}, {}, {Category: "摄影"}}, IdeaHistory: []data.IdeaHistory{
		{Summary: ideas.Summary{Category: "摄影"}},
		{Summary: ideas.Summary{Category: "旅行"}},
		{Key: "withheld:1", Summary: ideas.Summary{Category: "不可见"}},
	}}
	if got := ideaCategories(proactivity.ModelPacket(p)); !slices.Equal(got, []string{"学习成长", "摄影", "旅行"}) {
		t.Fatal(got)
	}
}
