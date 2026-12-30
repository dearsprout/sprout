package observer

import (
	"context"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func ProactiveResearchPrompt(ctx context.Context) string {
	return ProactiveToolsContract(ctx) + "\n" + promptdata.Resolve(ctx, "proactivity/research-select")
}

type proactiveResearchPick func(context.Context) ([]string, error)

func (r *Service) prepareProactiveResearch(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, save func() error) error {
	pick := func(ctx context.Context) ([]string, error) {
		var chosen struct {
			TopicIDs []string `json:"topicIds"`
		}
		input := struct {
			Topics map[string]string      `json:"publicTopics"`
			Packet proactivitydata.Packet `json:"packet"`
		}{proactivitydata.PublicTopics(), choiceContext(cp.Packet)}
		err := r.GenerateJSON(r.Stage(ctx, "research-select"), work.Model, ProactiveResearchPrompt(ctx), input, &chosen)
		return chosen.TopicIDs, err
	}
	return r.researchTopics(ctx, work.Model, cp, save, pick)
}
