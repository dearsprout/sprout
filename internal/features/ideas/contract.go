package ideas

import (
	"context"
	"encoding/json"
	"fmt"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func preparationLimits() map[string]any {
	return map[string]any{
		"proposalAndItemIdPattern": proposalKey.String(),
		"detail":                   map[string]int{"maxItems": 6, "titleBytes": 240, "summaryBytes": 1200, "previewTitleBytes": 240, "previewDescriptionBytes": 1600, "itemTitleBytes": 240, "itemSummaryBytes": 1200},
		"markdown":                 map[string]int{"sectionBytes": 24000, "allSectionsBytes": 64000},
		"materials":                map[string]int{"titleRunes": 100, "itemBytes": 24000, "totalBytes": 64000},
	}
}

func preparationContract(ctx context.Context) string {
	limits, _ := json.Marshal(preparationLimits())
	example, _ := json.Marshal(ideasdata.BuildSpec{Version: 1, Kind: DynamicBuild, Materials: map[string]string{"counter": "计数初值为 0，支持加一、重置和重新打开后读取最新值。"}})
	return fmt.Sprintf(promptdata.Resolve(ctx, "idea/preparation-contract"), limits, example)
}
