package contract

import (
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func (o Operations) Current(work workdata.Work, pending []llm.ToolCall) AssistantActivity {
	if work.Kind != workdata.KindChat {
		return ""
	}
	if len(pending) > 0 {
		if kind := o.Displays[pending[0].Name].Activity; kind != "" && kind != tooldata.NoActivity {
			return AssistantActivity(kind)
		}
	}
	if work.GoalCategory.Valid() {
		return AssistantSettingGoal
	}
	return ""
}
