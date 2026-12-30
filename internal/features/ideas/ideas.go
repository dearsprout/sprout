package ideas

import (
	"cmp"
	"slices"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func List() []ideasdata.Summary {
	return []ideasdata.Summary{readingIdea().Summary}
}

func Get(id string) (ideasdata.Detail, error) {
	detail := readingIdea()
	if id != detail.ID {
		return ideasdata.Detail{}, recorderr.ErrNotFound
	}
	return detail, nil
}

func Build(id string, input ideasdata.ExecuteInput) (ideasdata.Plan, error) {
	detail, err := Get(id)
	if err != nil {
		return ideasdata.Plan{}, err
	}
	return buildReadingPlan(detail, input)
}

func buildReadingPlan(detail ideasdata.Detail, input ideasdata.ExecuteInput) (ideasdata.Plan, error) {
	materials := make(map[string]string)
	var selectable []ideasdata.Item
	for _, item := range detail.Items {
		if item.Selectable {
			selectable = append(selectable, item)
			materials[item.ID] = readingSection(item.ID)
		}
	}
	detail.Items = selectable
	detail.Summary = selectedSummary(detail, input)
	return prepareApp(detail, nil, &ideasdata.BuildSpec{Version: 1, Kind: DynamicBuild, Materials: materials}, input)
}

func readingIdea() ideasdata.Detail {
	return ideasdata.Detail{
		Summary: ideasdata.Summary{
			ID: "short-story-practice", Category: "学习成长", Icon: "open_book", Title: "短篇阅读练习",
			Summary: "用四周建立每周两次、每次十分钟的短篇阅读习惯。", Kind: chatdata.SessionApp,
		},
		Preview: ideasdata.Preview{
			Title: "搭建短篇阅读练习", Description: "按勾选项搭建动态页面，保存练习内容。",
		},
		Items: []ideasdata.Item{
			{ID: "weekly-plan", Title: "四周计划", Summary: "每周安排两次十分钟的阅读。", Selectable: true},
			{ID: "reading-log", Title: "阅读记录", Summary: "保存篇名、分钟和日期，查看八次阅读的进度。", Selectable: true},
			{ID: "reflection", Title: "读后回顾", Summary: "用三个简短问题整理读后感。", Selectable: true},
		},
	}
}

func readingSection(id string) string {
	switch id {
	case "weekly-plan":
		return "将以下四周计划放入可编辑清单，保存每周的修改和勾选进度。\n- 第 1 周：选一篇短故事。两次各读十分钟，熟悉人物和场景。\n" +
			"- 第 2 周：继续读，标记一个意外的转折。\n" +
			"- 第 3 周：换一位作者，记下写法的一个不同。\n" +
			"- 第 4 周：重读最喜欢的一段，选好下一篇。"
	case "reading-log":
		return "初始记录为空，目标 8 次。按篇名、分钟、日期保存记录，可选填读到哪里和想重读的一句，支持列表、编辑、删除、修改目标，统计完成次数、目标进度和累计分钟。可参考 extensions/skills/sprout-app-building/templates/reading/。"
	case "reflection":
		return "保存以下问题的可编辑回答，初始为空。\n1. 哪个细节让我想继续读？\n2. 故事结束时，我对哪位人物的想法变了？\n3. 下次我想试读怎样的故事？"
	default:
		return ""
	}
}

// RankCatalog uses shared user-message evidence for existing cards. A vote
// counts once per related card, even when several sources overlap. Broader
// semantic preferences are handled when preparing the next set of ideas.
func RankCatalog(cards []ideasdata.Summary, sources map[string][]string, votes map[string]string) {
	if len(votes) == 0 {
		return
	}
	score := make(map[string]int)
	for _, card := range cards {
		for id, vote := range votes {
			if id == card.ID || !slices.ContainsFunc(sources[card.ID], func(ref string) bool {
				return slices.Contains(sources[id], ref)
			}) {
				continue
			}
			switch vote {
			case "feedback_up":
				score[card.ID]++
			case "feedback_down":
				score[card.ID]--
			}
		}
	}
	slices.SortStableFunc(cards, func(a, b ideasdata.Summary) int { return cmp.Compare(score[b.ID], score[a.ID]) })
}
