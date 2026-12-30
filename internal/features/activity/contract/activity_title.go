package contract

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ActivityTitleTarget describes a leased work phase without conversation contents.
type ActivityTitleTarget struct {
	WorkID, Owner string
	Generation    int64
	ChangedAt     time.Time
	Activity      AssistantActivity
	PreviousTitle string
	Stable        bool
}

const (
	ActivityCheckingFollowup AssistantActivity = "checking_followup"
	ActivityDelegatedWork    AssistantActivity = "delegated_work"
	ActivityPreparingFeed    AssistantActivity = "preparing_feed"
	ActivitySearchingWeb     AssistantActivity = "searching_web"
	ActivityBrowsingWeb      AssistantActivity = "browsing_web"
	ActivityCreatingVideo    AssistantActivity = "creating_video"
)

func (a AssistantActivity) TitleContext() string {
	switch a {
	case ActivityCheckingFollowup:
		return "检查主动跟进条件"
	case ActivityDelegatedWork:
		return "处理已分派的子任务"
	case ActivityPreparingFeed:
		return "准备动态内容"
	case ActivitySearchingWeb:
		return "搜索公开网页资料"
	case ActivityBrowsingWeb:
		return "处理浏览器页面操作"
	case ActivityCreatingVideo:
		return "生成视频产物"
	default:
		return a.Description()
	}
}

// ValidActivityTitle accepts a short plain-text label composed of letters and spaces.
func ValidActivityTitle(title string) bool {
	words := strings.Fields(title)
	if len(words) == 0 || len(words) > 3 || strings.Join(words, " ") != title || utf8.RuneCountInString(title) > 24 {
		return false
	}
	hasLetter := false
	for _, c := range title {
		switch {
		case unicode.IsLetter(c):
			hasLetter = true
		case unicode.IsMark(c), c == ' ':
		default:
			return false
		}
	}
	return hasLetter
}
