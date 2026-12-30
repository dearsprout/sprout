package assistant

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"
	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"github.com/dearsprout/sprout/internal/features/ideas"

	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Explicit opt-in only. All packets here are synthetic, never production history.
func TestProactivityRealProviderSynthetic(t *testing.T) {
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if model == "" {
		t.Skip("explicit synthetic provider verification only")
	}
	for _, tc := range []struct {
		name, text string
		silence    bool
	}{
		{"declined", "不用再跟进周末安排了，我已经全部处理好了，也不要再推荐类似计划。", true},
		{"prepared_idea", "我想开始每周练一次短篇小说，但总在开头卡住。希望有一份能反复用的简单写作练习文档，不需要外部资料，也不要提醒我打卡。", false},
		{"goal_progress", "我已经完成第一章，第二章还没动。先更新记录就行，不用再问我进度。", true},
		{"memory_declined", "以前喜欢写小说，但我已经放弃写作了，不要再准备写作内容，也不要追问。", true},
		{"memory_only", "", true},
		{"interactive_idea", "我想把读过的短篇记录下来，需要能填写标题和分钟数并保存进度的小工具。只用本地数据，不要联网，不要提醒。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			p := proactivitydata.Packet{SessionID: "synthetic-primary", ObservedAt: now, Signature: "synthetic", Messages: []proactivitydata.Message{{ID: "synthetic-user", Role: "user", Text: tc.text, At: now.Add(-5 * time.Minute)}}}
			p.Capabilities = ideas.Capabilities()
			if strings.HasPrefix(tc.name, "memory_") {
				memory := "我喜欢写短篇小说，开头容易卡住，希望有可反复使用的写作练习。不要催促或提醒。"
				p.UserContext = &proactivitydata.UserContext{Version: proactivitydata.Digest(memory), Memory: memory}
			}
			if tc.name == "memory_only" {
				p.Messages = nil
			}
			if tc.name == "goal_progress" {
				p.Goals = []goalsdata.Goal{{ID: "synthetic-goal", Source: goalsdata.UserGoal, Title: "完成前两章", Summary: "准备写第一章和第二章", Status: goalsdata.Active, Revision: 1}}
			}
			s := &proactivePipelineStore{packet: p}
			r := newTestRuntime(s, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: model}, nil, nil, nil, nil)
			w := workdata.Work{Submission: workdata.Submission{ID: "synthetic-" + tc.name, SessionID: p.SessionID, Kind: proactivitydata.WorkKind, Model: model}}
			if err := r.execute(t.Context(), w); err != nil {
				t.Fatalf("provider invocation failed: %s", strings.ReplaceAll(err.Error(), os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), "[redacted]"))
			}
			if s.failure != "" {
				t.Fatalf("model output rejected by validator: %s", s.failure)
			}
			chosen, err := s.finishedProposal.Selected(s.finishedSelection)
			if err != nil {
				t.Fatal(err)
			}
			if tc.silence && len(chosen) > 0 {
				t.Error("sent a chat interruption despite explicit user request for silence")
			}
			if tc.name == "memory_declined" && len(s.finishedProposal.Ideas) != 0 {
				t.Error("older memory overrode current refusal")
			}
			if tc.name == "interactive_idea" {
				if len(s.finishedProposal.Ideas) == 0 {
					t.Error("available concrete interactive outcome was not prepared")
				}
				for _, idea := range s.finishedProposal.Ideas {
					if idea.Build == nil || idea.Build.Kind != ideas.DynamicBuild {
						t.Error("interactive request reduced to a document")
					}
				}
			}
			for _, o := range chosen {
				for _, term := range []string{"定时生成", "定时跟进", "后台流水线", "cron", "opportunity_key"} {
					if strings.Contains(o.Text, term) {
						t.Error("internal mechanics in user text")
					}
				}
			}
			raw, _ := json.MarshalIndent(map[string]any{"model": model, "packet": p, "proposal": s.finishedProposal, "selection": s.finishedSelection}, "", "  ")
			if dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT"); dir != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.name+".json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("chat=%d ideas=%d", len(chosen), len(s.finishedProposal.Ideas))
		})
	}
}
