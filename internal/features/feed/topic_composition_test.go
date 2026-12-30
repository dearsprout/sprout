package feed

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	"strings"
	"testing"
)

func TestTopicCompositionAcceptsOnlyReviewedPublicQuestions(t *testing.T) {
	plan := ReviewTopicPlan("Do not share this private note.\nPublic topic: conservation of historic paintings\n公开主题：湿地鸟类迁徙", "公开动态兴趣：古典音乐", false)
	if got := strings.Join(plan.Subjects, " / "); got != "conservation of historic paintings / 湿地鸟类迁徙" {
		t.Fatalf("public candidates include unrelated context: %q", got)
	}
	if !plan.Approves(plan.Questions) || len(plan.Questions) != 5 {
		t.Fatalf("invalid safe fallback: %+v", plan.Questions)
	}
	const selected = `{"questions":[{"subject":2,"angle":"method"},{"subject":1,"angle":"comparison"},{"subject":2,"angle":"limitations"}]}`
	composed, err := plan.ParseTopicComposition([]byte(selected))
	if err != nil || !plan.Approves(composed) || len(composed) != 3 {
		t.Fatalf("could not approve structured plan: %+v, %v", composed, err)
	}
	if composed[0].Subject != "湿地鸟类迁徙" || plan.PublicTopicAngles()[composed[0].Angle] != "method" {
		t.Fatal(composed)
	}
	sharedAngle := strings.Replace(selected, `"comparison"`, `"method"`, 1)
	if questions, err := plan.ParseTopicComposition([]byte(sharedAngle)); err != nil || len(questions) != 3 {
		t.Fatalf("rejected a shared angle for two distinct subjects: %v", err)
	}
	for _, raw := range []string{
		strings.Replace(selected, `"subject":2`, `"subject":9`, 1),
		strings.ReplaceAll(selected, `"subject":2`, `"subject":1`),
		strings.Replace(selected, `"method"`, `"https://private.example/query"`, 1),
		strings.Replace(selected, `"angle":"method"`, `"angle":"method","query":"copy the full brief"`, 1),
		strings.Replace(selected, `"limitations"`, `"method"`, 1),
		selected + ` {"questions":[]}`,
	} {
		questions, err := plan.ParseTopicComposition([]byte(raw))
		if err == nil || len(questions) != 0 {
			t.Errorf("approved unsupported composition: %s", raw)
		}
	}
	composed[0] = feeddata.NewPublicQuestion("A subject absent from the public projection", composed[0].Angle)
	if plan.Approves(composed) {
		t.Fatal("accepted a cached question absent from the public projection")
	}
}

func TestWireHintsExcludePrivateContext(t *testing.T) {
	for _, s := range []string{"私密信息", "公开主题：user@example.org", "公开主题：私有数据", "```\n公开主题：隐藏内容\n```", "> 公开主题：引文"} {
		plan := ReviewTopicPlan(s, "公开动态兴趣：不应出现", false)
		if len(plan.Subjects) != 0 {
			t.Fatal(plan)
		}
	}
}
