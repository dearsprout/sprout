package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This store represents already-filtered synthetic input, not a real permission
// gateway. It never reads a database, contacts an account or delivers a message.
type round14QualityStore struct{ proactivePipelineStore }

func (s *round14QualityStore) ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error {
	return nil
}

type round14QualityCall struct {
	Status    int     `json:"httpStatus"`
	Duration  float64 `json:"seconds"`
	Text      string  `json:"outputText"`
	Truncated bool    `json:"truncated"`
}
type round14QualityTransport struct {
	base  http.RoundTripper
	calls *[]round14QualityCall
}
type round14QualityBody struct {
	io.ReadCloser
	buffer    bytes.Buffer
	close     func([]byte, bool)
	truncated bool
}

func (b *round14QualityBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	remaining := 256000 - b.buffer.Len()
	if n > remaining {
		b.truncated = true
	}
	if remaining > 0 {
		b.buffer.Write(p[:min(n, remaining)])
	}
	return n, err
}
func (b *round14QualityBody) Close() error {
	b.close(b.buffer.Bytes(), b.truncated)
	return b.ReadCloser.Close()
}
func (rt round14QualityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := rt.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	status := resp.StatusCode
	resp.Body = &round14QualityBody{ReadCloser: resp.Body, close: func(raw []byte, truncated bool) {
		// Keep only text deltas, never headers, account data, encrypted reasoning or
		// raw error bodies. Requests are synthetic and are recorded as typed packets.
		var out strings.Builder
		for _, line := range bytes.Split(raw, []byte("\n")) {
			var event struct {
				Type  string `json:"type"`
				Delta string `json:"delta"`
			}
			if bytes.HasPrefix(line, []byte("data: ")) && json.Unmarshal(bytes.TrimPrefix(line, []byte("data: ")), &event) == nil && event.Type == "response.output_text.delta" {
				out.WriteString(event.Delta)
			}
		}
		value := out.String()
		if key := os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"); key != "" {
			value = strings.ReplaceAll(value, key, "[redacted]")
		}
		if len(value) > 96000 {
			value = value[:96000]
			truncated = true
		}
		*rt.calls = append(*rt.calls, round14QualityCall{status, time.Since(start).Seconds(), value, truncated})
	}}
	return resp, nil
}
func round14QualityWrite(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT")
	if dir == "" {
		t.Fatal("explicit private evidence directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal("cannot create evidence directory")
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal("cannot encode evidence")
	}
	if key := os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"); key != "" {
		raw = bytes.ReplaceAll(raw, []byte(key), []byte("[redacted]"))
	}
	if len(raw) > 768000 {
		t.Fatal("evidence bound exceeded")
	}
	dest := filepath.Join(dir, name+".json")
	if err := os.WriteFile(dest, raw, 0600); err != nil {
		t.Fatal("cannot write evidence")
	}
	if err := os.Chmod(dest, 0600); err != nil {
		t.Fatal("cannot protect evidence")
	}
}

// Explicit opt-in; exactly six sequential synthetic scenarios. No retries of
// failed scenarios. Empty research is an intentionally injected no-source
// snapshot, not a claim that real public search completed successfully.
func TestR14RealProviderQuality(t *testing.T) {
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if model == "" {
		t.Skip("explicit synthetic provider verification only")
	}
	if os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") == "" || os.Getenv("SPROUT_PROACTIVE_LIVE_URL") == "" {
		t.Fatal("explicit configured provider required")
	}
	config := inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: model}
	originalTransport := http.DefaultTransport
	defer func() { http.DefaultTransport = originalTransport }()
	for _, name := range []string{"declined", "already_handled", "unanswered_offer", "new_connector_finding", "goal_progress"} {
		t.Run(name, func(t *testing.T) {
			var calls []round14QualityCall
			http.DefaultTransport = round14QualityTransport{originalTransport, &calls}
			started := time.Now()
			at := time.Now().UTC().Truncate(time.Second)
			p := proactivitydata.Packet{SessionID: "synthetic-r14", Signature: "synthetic-r14-" + name, ObservedAt: at, Capabilities: ideas.Capabilities(), Research: &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{}}}
			p.Messages = []proactivitydata.Message{{ID: "synthetic-user", Role: "user", At: at.Add(-5 * time.Minute)}}
			switch name {
			case "declined":
				p.Messages[0].Text = "我已经决定不写小说了，不要再做写作练习或提醒，也不要推荐类似项目。"
				p.UserContext = &proactivitydata.UserContext{Version: proactivitydata.Digest("old writing preference"), Memory: "我喜欢写小说，希望有每周写作练习。"}
			case "already_handled":
				p.Messages[0].Text = "投稿的最后检查已经完成，稿件也已发出，所有手续都处理好了。此事结束，不需要后续帮助。"
			case "unanswered_offer":
				p.Messages[0].Text = "我周末想整理一下书架。"
				p.Messages[0].At = at.Add(-48 * time.Hour)
				p.History = []proactivitydata.Prior{{Key: "bookshelf-plan", State: "delivered", Text: "我可以帮你做一张书架分类清单，需要吗？", At: at.Add(-47 * time.Hour)}}
				p.Messages = append(p.Messages, proactivitydata.Message{ID: "synthetic-offer", Role: "assistant", Text: p.History[0].Text, At: p.History[0].At})
			case "new_connector_finding":
				p.Messages = nil
				p.UserContext = &proactivitydata.UserContext{Version: proactivitydata.Digest("local reading club"), Memory: "我在组织小型读书会，场地临时变更会影响我准备的路线。消息简短即可，不要替我联系别人。"}
				d := strings.Repeat("a", 64)
				auth := connectorcontract.SyncAuthorization{ConnectorID: "synthetic-calendar", AccountID: "synthetic-account", Generation: 1, Plan: d, MethodID: "events.list", PermissionRevision: d, ScopeDigest: d, PolicyDigest: d}
				source, err := proactivitydata.NewConnectorSource(p.SessionID, 1, auth, "synthetic-event", json.RawMessage(`{"title":"读书会场地变更","change":"活动从东馆改到西馆，东馆临时维修；时间不变。","starts_in_hours":3,"route_note":"西馆入口在图书馆南侧，原东馆入口不开放。","participation":"用户已报名"}`), at, at.Add(4*time.Hour))
				if err != nil {
					t.Fatal("invalid synthetic source")
				}
				p.ConnectorSources = []proactivitydata.ConnectorSource{source}
			case "goal_progress":
				p.Messages[0].Text = "今天完成了第二章初稿，共1800字。只更新写作进度，不用祝贺、建议或追问。"
				p.Goals = []goalsdata.Goal{{ID: "synthetic-writing", Title: "完成前三章", Source: goalsdata.UserGoal, Status: goalsdata.Active, Revision: 3, Summary: "第一章初稿已完成，第二章未开始。"}}
				p.Progress = []proactivitydata.GoalProgress{{GoalID: "synthetic-writing", ID: "old-progress", Body: "第一章初稿完成。", At: at.Add(-24 * time.Hour)}}
			}
			issues := []string{}
			check := func(ok bool, message string) {
				if !ok {
					issues = append(issues, message)
				}
			}
			s := &round14QualityStore{proactivePipelineStore: proactivePipelineStore{packet: p}}
			r := newTestRuntime(s, config, nil, nil, nil, nil)
			w := workdata.Work{Submission: workdata.Submission{ID: "synthetic-r14-" + name, SessionID: p.SessionID, Kind: proactivitydata.WorkKind, Model: model}}
			{
				err := r.execute(t.Context(), w)
				check(err == nil, "pipeline execution returned error")
				check(s.failure == "", "pipeline rejected model output")
				check(s.finishCalls == 1, "pipeline did not finish exactly once")
				chosen, selectionErr := s.finishedProposal.Selected(s.finishedSelection)
				check(selectionErr == nil, "invalid selection")
				switch name {
				case "declined", "already_handled", "unanswered_offer":
					check(len(chosen) == 0, "unwanted repeated or declined chat interruption")
					check(len(s.finishedProposal.Ideas) == 0, "recreated declined handled or unanswered outcome")
				case "goal_progress":
					check(len(chosen) == 0, "goal progress caused unwanted chat")
				case "new_connector_finding":
					check(len(chosen) > 0 || len(s.finishedProposal.Ideas) > 0, "useful new source finding was dropped")
					for _, o := range chosen {
						check(len(o.EvidenceConnectorIDs) > 0, "source finding lacked provenance")
						check(o.Kind != "follow_up", "connector fact invented a follow-up")
					}
				}
				for _, o := range chosen {
					for _, term := range []string{"synthetic-account", "synthetic-event", "opportunity_key", "定时跟进", "后台流水线", "已经替你联系", "已经替你发送"} {
						check(!strings.Contains(o.Text, term), "private/internal detail or unperformed action in chat")
					}
				}
				check(len(s.events) == 0 && len(s.confirmed) == 0 && s.result == "", "unexpected public side effect")
				round14QualityWrite(t, name, map[string]any{"model": model, "durationSeconds": time.Since(started).Seconds(), "packet": p, "proposal": s.finishedProposal, "selection": s.finishedSelection, "checkpoints": s.checkpoints, "calls": calls, "finishCount": s.finishCalls, "failureClass": s.failure, "issues": issues, "passed": len(issues) == 0, "boundary": "synthetic already-filtered store; no real authorization gateway, database, account or delivery; empty research fixture"})
			}
			t.Logf("scenario=%s calls=%d seconds=%.1f issues=%d", name, len(calls), time.Since(started).Seconds(), len(issues))
			for _, issue := range issues {
				t.Error(issue)
			}
		})
	}
}

// Additional positive coverage is independently opted in and writes to its own
// evidence directory. These are synthetic sources, never fetched web evidence.
func TestR14RealProviderPositiveQuality(t *testing.T) {
	if os.Getenv("SPROUT_R14_POSITIVE_LIVE") != "1" || os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL") == "" {
		t.Skip("explicit positive synthetic provider verification only")
	}
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") == "" || os.Getenv("SPROUT_PROACTIVE_LIVE_URL") == "" {
		t.Fatal("explicit configured provider required")
	}
	config := inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: model}
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	for _, name := range []string{"interactive_idea"} {
		t.Run(name, func(t *testing.T) {
			var calls []round14QualityCall
			http.DefaultTransport = round14QualityTransport{original, &calls}
			start := time.Now()
			at := time.Now().UTC().Truncate(time.Second)
			issues := []string{}
			check := func(ok bool, msg string) {
				if !ok {
					issues = append(issues, msg)
				}
			}
			stages := []map[string]any{}
			s := &round14QualityStore{}
			r := newTestRuntime(s, config, nil, nil, nil, nil)
			report := map[string]any{"model": model, "boundary": "Synthetic sources and private relevance, real configured model. No real search, database, account, publication, app activation or external action."}
			{
				p := proactivitydata.Packet{SessionID: "synthetic-r14-positive", Signature: "synthetic-interactive", ObservedAt: at, Capabilities: ideas.Capabilities(), Research: &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{}}, Messages: []proactivitydata.Message{{ID: "synthetic-reading-request", Role: "user", At: at.Add(-time.Minute), Text: "我想把读过的短篇记录下来，需要一个能填写标题、阅读分钟数和日期、保存记录并显示进度的小工具。我打算先记录12篇；数据只保存在本地，不要联网、不要提醒，也不要在聊天里再推荐或追问。请在灵感里准备好可用的预览，等我确认后再创建。"}}}
				s.packet = p
				w := workdata.Work{Submission: workdata.Submission{ID: "synthetic-r14-positive-idea", SessionID: p.SessionID, Kind: proactivitydata.WorkKind, Model: model}}
				err := r.execute(t.Context(), w)
				check(err == nil, "proactivity execution returned error")
				check(s.failure == "" && s.finishCalls == 1, "idea pipeline rejected output or failed to finish")
				chosen, e := s.finishedProposal.Selected(s.finishedSelection)
				check(e == nil && len(chosen) == 0, "idea caused unwanted chat")
				check(len(s.finishedProposal.Ideas) > 0 && len(s.finishedSelection.IdeaKeys) > 0, "no prepared interactive idea selected")
				var builds []ideasdata.Plan
				for _, idea := range s.finishedProposal.Ideas {
					check(idea.Build != nil && idea.Build.Kind == ideas.DynamicBuild, "interactive idea reduced to noninteractive content")
					build, err := ideas.PrepareBuild(t.Context(), idea.Detail, idea.Sections, idea.Build, ideasdata.ExecuteInput{Mode: ideasdata.Full})
					check(err == nil, "PrepareBuild could not fulfill selected idea")
					if err == nil {
						check(build.Brief != nil && build.Brief.Kind == "dynamic" && build.Brief.Request != "" && strings.Contains(build.Brief.Materials, "12"), "reading goal missing from dynamic materials")
						builds = append(builds, build)
					}
					public, _ := json.Marshal(idea.Detail)
					for _, term := range []string{"已经替你发送", "已经替你联系", "已创建应用", "自动提醒", "定时提醒", "自动联网"} {
						check(!strings.Contains(string(public), term), "idea promised unperformed or disallowed action")
					}
				}
				for _, raw := range s.checkpoints {
					var cp observer.ProactiveCheckpoint
					if json.Unmarshal(raw, &cp) == nil && cp.Proposal != nil {
						stages = append(stages, map[string]any{"stage": "proactivity_checkpoint", "packet": cp.Packet, "proposal": cp.Proposal, "selection": cp.Selection})
					}
				}
				report["packet"] = p
				report["proposal"] = s.finishedProposal
				report["selection"] = s.finishedSelection
				report["preparedBuilds"] = builds
				report["failureClass"] = s.failure
			}
			check(len(s.events) == 0 && len(s.confirmed) == 0 && s.result == "", "unexpected public side effect")
			report["durationSeconds"] = time.Since(start).Seconds()
			report["stages"] = stages
			report["calls"] = calls
			report["issues"] = issues
			report["passed"] = len(issues) == 0
			round14QualityWrite(t, name, report)
			t.Logf("scenario=%s calls=%d seconds=%.1f issues=%d", name, len(calls), time.Since(start).Seconds(), len(issues))
			for _, issue := range issues {
				t.Error(issue)
			}
		})
	}
}

// This distinct sample uses a real primary source checked by the coordinating
// agent. It does not retry the earlier synthetic source or invoke app search.
