package contract

import (
	"crypto/sha256"
	"encoding/hex"

	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const TopicComposerVersion = 6

const TopicPlanWorkKind = workdata.KindFeedTopicPlan

type TopicPlanKey struct {
	PromptSHA256    [sha256.Size]byte
	TestimonySHA256 [sha256.Size]byte
	ComposerVersion int
}

func (k TopicPlanKey) WorkInput() string {
	return hex.EncodeToString(k.PromptSHA256[:]) + ":" + hex.EncodeToString(k.TestimonySHA256[:]) + ":" + strconv.Itoa(k.ComposerVersion)
}

type PublicQuestion struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Angle   int    `json:"angle"`
}

type TopicPlan struct {
	Key       TopicPlanKey
	Subjects  []string
	Questions []PublicQuestion
}

var publicAngles = []string{"announcement", "evidence", "independent_reporting", "comparison", "method", "limitations", "corroboration", "release", "toolchain_update", "upgrade_impact"}

func (p TopicPlan) PublicTopicAngles() []string { return slices.Clone(publicAngles) }

var (
	longNumber  = regexp.MustCompile(`\p{N}{5,}|(\p{N}[ -]*){7,}`)
	longToken   = regexp.MustCompile(`[A-Za-z0-9_-]{25,}`)
	PrivateTerm = regexp.MustCompile(`(?i)(\b(localhost|internal|private|credential|password|secret|bearer|api[- ]key|access[- ]token)\b|我家|我的|我们|我司|本人|住在|内部|私有|私密|身份证|住址|手机号|电话|邮箱|密码|秘钥|密钥|令牌)`)
)

var (
	ExcludedNatural = regexp.MustCompile(`(?i)不要|不看|不阅读|不关注|不跟踪|不接收|无关|不相关|忽略|排除|避开|除外|以外|不是|未授权|例如|比如|举例|示例|反例|\b(?:except|exclude|excluded|avoid|ignore|not|unrelated|example|e\.g\.)\b|don't|do not`)
)

func TopicPromptDigest(brief string) [sha256.Size]byte {
	return sha256.Sum256([]byte(brief))
}

// Approves checks a composed or cached plan against the current public projection.
// Matching a cache key alone does not make its contents usable for search.
func (p TopicPlan) Approves(questions []PublicQuestion) bool {
	if len(p.Subjects) == 0 || len(questions) < 3 || len(questions) > 5 {
		return false
	}
	ids := make(map[string]bool, len(questions))
	subjects := make(map[string]bool, len(p.Subjects))
	angles := make(map[int]bool, len(questions))
	for _, question := range questions {
		if ids[question.ID] || !p.ApprovesQuestion(question) {
			return false
		}
		ids[question.ID], subjects[question.Subject], angles[question.Angle] = true, true, true
	}
	return len(subjects) == len(p.Subjects) && len(angles) >= 2
}

func (p TopicPlan) ApprovesQuestion(q PublicQuestion) bool {
	return slices.Contains(p.Subjects, q.Subject) && q.Angle >= 0 && q.Angle < len(publicAngles) && ValidPublicSubject(q.Subject) && q.ID == questionID(q.Subject, q.Angle)
}
func NewPublicQuestion(subject string, angle int) PublicQuestion {
	return PublicQuestion{ID: questionID(subject, angle), Subject: subject, Angle: angle}
}

func TopicProseLines(text string) []string {
	var lines []string
	var fence string
	inComment := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if inComment {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if strings.Contains(line, "<!--") {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		if strings.HasPrefix(line, ">") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func ValidPublicSubject(subject string) bool {
	if !utf8.ValidString(subject) || utf8.RuneCountInString(subject) < 2 || utf8.RuneCountInString(subject) > 120 ||
		longNumber.MatchString(subject) || longToken.MatchString(subject) || PrivateTerm.MatchString(subject) {
		return false
	}
	// Exclude URL, network/path and account locator syntax. Only explicit declarations are eligible.
	return !strings.ContainsFunc(subject, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsNumber(r) &&
			!strings.ContainsRune(" -'’·()（）", r)
	})
}

func questionID(subject string, angle int) string {
	digest := sha256.Sum256([]byte(subject + "\x00" + strconv.Itoa(angle)))
	return hex.EncodeToString(digest[:12])
}
