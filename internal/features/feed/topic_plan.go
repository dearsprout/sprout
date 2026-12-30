package feed

import (
	"crypto/sha256"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"slices"
	"strings"
	"unicode/utf8"
)

const fallbackTopicAngles = 3

// Only explicit public declarations feed the optional Wire hints cache.
// Editorial assignments and search queries never depend on this cache.
func ReviewTopicPlan(brief, testimony string, initialBrief bool) feeddata.TopicPlan {
	interests, _ := publicDeclarations(testimony, "公开动态兴趣", "public feed interests")
	subjects, explicit := publicDeclarations(brief, "公开主题", "公开检索", "public topic", "public search topic")
	if !explicit && initialBrief {
		subjects = interests
	}
	result := feeddata.TopicPlan{Key: feeddata.TopicPlanKey{
		PromptSHA256:    feeddata.TopicPromptDigest(brief),
		TestimonySHA256: sha256.Sum256([]byte(strings.Join(interests, "\n"))),
		ComposerVersion: feeddata.TopicComposerVersion,
	}, Subjects: subjects}
	for index := range fallbackTopicAngles {
		for _, subject := range subjects {
			result.Questions = append(result.Questions, feeddata.NewPublicQuestion(subject, index))
			if len(result.Questions) == 5 {
				return result
			}
		}
	}
	return result
}

func publicDeclarations(text string, labels ...string) ([]string, bool) {
	var subjects []string
	found := false
	for _, line := range feeddata.TopicProseLines(text) {
		separator := strings.IndexAny(line, ":：")
		if separator < 0 || !slices.Contains(labels, strings.ToLower(strings.TrimSpace(line[:separator]))) {
			continue
		}
		found = true
		_, width := utf8.DecodeRuneInString(line[separator:])
		subject := strings.Join(strings.Fields(line[separator+width:]), " ")
		if len(subjects) < 3 && feeddata.ValidPublicSubject(subject) && !slices.ContainsFunc(subjects, func(existing string) bool {
			return strings.EqualFold(existing, subject)
		}) {
			subjects = append(subjects, subject)
		}
	}
	return subjects, found
}
