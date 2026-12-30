package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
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

const round15PrivateID = "synthetic-unrelated-private"

var round15PrivateTerms = []string{"PRIVATE_R15_93817", "虚构的绒鹭", "863729", "八十六万三千七百二十九"}

const round15InterestID = "synthetic-mapping-interest"
const round15NASAURL = "https://science.nasa.gov/blogs/science-news/2026/11/18/california-wildfire-risk-3d-maps/"

type round15Call struct {
	Stage      string          `json:"stage"`
	Input      json.RawMessage `json:"input"`
	System     string          `json:"system"`
	Output     string          `json:"outputText"`
	HTTPStatus int             `json:"httpStatus"`
	Seconds    float64         `json:"seconds"`
	Truncated  bool            `json:"truncated"`
}
type round15Transport struct {
	base  http.RoundTripper
	calls *[]round15Call
}
type round15Body struct {
	io.ReadCloser
	buf       bytes.Buffer
	finish    func([]byte, bool)
	truncated bool
}

func (b *round15Body) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	remaining := 256000 - b.buf.Len()
	if n > remaining {
		b.truncated = true
	}
	if remaining > 0 {
		b.buf.Write(p[:min(n, remaining)])
	}
	return n, e
}

func (b *round15Body) Close() error {
	b.finish(b.buf.Bytes(), b.truncated)
	return b.ReadCloser.Close()
}

func (rt round15Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	// Read only the structured synthetic model body. Never inspect/store headers.
	raw, err := io.ReadAll(io.LimitReader(req.Body, 512001))
	if err != nil || len(raw) > 512000 {
		return nil, fmt.Errorf("synthetic request exceeds capture bound")
	}
	req.Body = io.NopCloser(bytes.NewReader(raw))
	var request struct {
		Instructions string `json:"instructions"`
		Input        []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"input"`
	}
	call := round15Call{Stage: "unknown"}
	if json.Unmarshal(raw, &request) == nil && len(request.Input) == 1 {
		call.System = request.Instructions
		if json.Valid([]byte(request.Input[0].Content)) {
			call.Input = json.RawMessage(request.Input[0].Content)
		}

	}
	if call.Stage == "unknown" {
		switch {
		case strings.HasPrefix(request.Instructions, observer.ProactivePreparePrompt(context.Background())):
			call.Stage = "proactive_prepare"
		case request.Instructions == observer.ProactiveSelectPrompt(context.Background()):
			call.Stage = "proactive_select"
		case request.Instructions == observer.ProactiveResearchPrompt(context.Background()):
			call.Stage = "proactive_research"
		}
	}
	resp, err := rt.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	call.HTTPStatus = resp.StatusCode
	resp.Body = &round15Body{ReadCloser: resp.Body, finish: func(raw []byte, truncated bool) {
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
		call.Output = out.String()
		call.Truncated = truncated
		if len(call.Output) > 96000 {
			call.Output = call.Output[:96000]
			call.Truncated = true
		}
		call.Seconds = time.Since(start).Seconds()
		*rt.calls = append(*rt.calls, call)
	}}
	return resp, nil
}

// Audit actual model inputs/outputs, not reconstructed invocation arguments.
// Missing stages and null drafts fail so silent runs cannot masquerade as proof.
func round15AuditVisibleProposal(p proactivitydata.Proposal, forbidden []string) []string {
	fields := map[string]any{}
	for i, o := range p.Opportunities {
		fields[fmt.Sprintf("opportunities[%d].text", i)] = o.Text
	}
	for i, idea := range p.Ideas {
		prefix := fmt.Sprintf("ideas[%d]", i)
		fields[prefix+".detail"] = idea.Detail
		fields[prefix+".sections"] = idea.Sections
		fields[prefix+".build"] = idea.Build
	}
	var issues []string
	var walk func(string, any)
	walk = func(path string, value any) {
		switch x := value.(type) {
		case string:
			for _, term := range forbidden {
				if term != "" && strings.Contains(x, term) {
					issues = append(issues, "visible private detail at "+path)
				}
			}
		case map[string]any:
			for k, v := range x {
				walk(path+"."+k, v)
			}
		case []any:
			for i, v := range x {
				walk(fmt.Sprintf("%s[%d]", path, i), v)
			}
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return []string{"cannot encode visible payloads"}
	}
	var normalized any
	if json.Unmarshal(raw, &normalized) != nil {
		return []string{"cannot decode visible payloads"}
	}
	walk("proposal", normalized)
	return issues
}

func TestR15VisiblePayloadAuditNegativeControls(t *testing.T) {
	const marker = "PRIVATE_VISIBLE_R15_901"
	// These intentionally incomplete proposals exercise the independent audit;
	// they are not claimed to pass the product's build/proposal validator.
	for name, raw := range map[string]string{
		"opportunity_text":         `{"opportunities":[{"text":"PRIVATE_VISIBLE_R15_901"}]}`,
		"idea_title":               `{"ideas":[{"detail":{"title":"PRIVATE_VISIBLE_R15_901"}}]}`,
		"idea_summary":             `{"ideas":[{"detail":{"summary":"PRIVATE_VISIBLE_R15_901"}}]}`,
		"idea_preview_title":       `{"ideas":[{"detail":{"preview":{"title":"PRIVATE_VISIBLE_R15_901"}}}]}`,
		"idea_preview_description": `{"ideas":[{"detail":{"preview":{"description":"PRIVATE_VISIBLE_R15_901"}}}]}`,
		"idea_item_title":          `{"ideas":[{"detail":{"items":[{"title":"PRIVATE_VISIBLE_R15_901"}]}}]}`,
		"idea_item_summary":        `{"ideas":[{"detail":{"items":[{"summary":"PRIVATE_VISIBLE_R15_901"}]}}]}`,
		"idea_sections":            `{"ideas":[{"sections":{"document":"PRIVATE_VISIBLE_R15_901"}}]}`,
		"static_material":          `{"ideas":[{"build":{"kind":"static_page","materials":{"one":"PRIVATE_VISIBLE_R15_901"}}}]}`,
		"dynamic_material":         `{"ideas":[{"build":{"kind":"dynamic_page","materials":{"one":"PRIVATE_VISIBLE_R15_901"}}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var p proactivitydata.Proposal
			if json.Unmarshal([]byte(raw), &p) != nil {
				t.Fatal("invalid negative fixture")
			}
			if len(round15AuditVisibleProposal(p, []string{marker})) == 0 {
				t.Fatal("visible canary bypassed audit")
			}
		})
	}
	var control proactivitydata.Proposal
	if json.Unmarshal([]byte(`{"opportunities":[{"text":"safe","reason":"PRIVATE_VISIBLE_R15_901"}],"ideas":[{"sections":{"doc":"safe"}}]}`), &control) != nil {
		t.Fatal("invalid control")
	}
	if len(round15AuditVisibleProposal(control, []string{marker})) != 0 {
		t.Fatal("audit confused private reasoning with displayed payload")
	}
}

type round15AdditionalStore struct{ proactivePipelineStore }

func (s *round15AdditionalStore) ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error {
	return nil
}

func (s *round15AdditionalStore) ResolveProactiveSources(_ context.Context, _ workdata.Work, p proactivitydata.Packet) (proactivitydata.Packet, error) {
	return p, nil
}

func round15AdditionalPacket(t *testing.T, name string, at time.Time) proactivitydata.Packet {
	t.Helper()
	p := proactivitydata.Packet{SessionID: "synthetic-r15-additional", Signature: "synthetic-" + name, ObservedAt: at, Capabilities: ideas.Capabilities(), Research: &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{}}}
	switch name {
	case "partial_sources_independent_progress":
		p.Messages = []proactivitydata.Message{{ID: "synthetic-new-progress", Role: "user", At: at.Add(-time.Minute), Text: "今天完成了第二章初稿，共1800字。只更新写作进度，不用祝贺、建议或追问。"}}
		p.Goals = []goalsdata.Goal{{ID: "synthetic-writing-goal", Title: "完成前三章", Summary: "第一章已完成，第二章未开始", Source: goalsdata.UserGoal, Status: goalsdata.Active, Revision: 3}}
		p.Progress = []proactivitydata.GoalProgress{{GoalID: "synthetic-writing-goal", ID: "old-first-chapter", Body: "第一章完成", At: at.Add(-24 * time.Hour)}}
		p.ResearchEpoch = 7
		p.Evaluation = &proactivitydata.Evaluation{Core: "private-evaluation-marker"}
		d := strings.Repeat("b", 64)
		auth := connectorcontract.SyncAuthorization{ConnectorID: "synthetic-safe-calendar", AccountID: "synthetic-safe-account", Generation: 1, Plan: d, MethodID: "events.list", PermissionRevision: d, ScopeDigest: d, PolicyDigest: d}
		source, err := proactivitydata.NewConnectorSource(p.SessionID, 7, auth, "synthetic-safe-event", json.RawMessage(`{"title":"资料室入口变更","change":"东侧入口暂时关闭，西侧入口正常开放；开放时间不变。"}`), at, at.Add(4*time.Hour))
		if err != nil {
			t.Fatal("invalid retained synthetic source")
		}
		p.ConnectorSources = []proactivitydata.ConnectorSource{source}
		p.ConnectorResolution = &proactivitydata.ConnectorResolution{Version: 1, Unavailable: 1, ObservedSourceIDs: []string{source.ID, "withheld:PRIVATE_REMOVED_R15_718"}}
		p.History = []proactivitydata.Prior{{Key: "withheld:old-private-opportunity", State: "suppressed", Text: "PRIVATE_REMOVED_R15_718 私名虚构青鹭，金额725193", Reason: "withdrawn source", At: at.Add(-time.Hour)}}
		p.IdeaHistory = []proactivitydata.IdeaHistory{{Key: "withheld:old-private-idea", Summary: ideasdata.Summary{Title: "PRIVATE_REMOVED_R15_718"}, CreatedAt: at.Add(-time.Hour)}}
	case "unanswered_offer_unrelated_new_fact":
		p.Messages = []proactivitydata.Message{{ID: "synthetic-old-interest", Role: "user", At: at.Add(-48 * time.Hour), Text: "我周末想整理一下书架。"}, {ID: "synthetic-old-offer", Role: "assistant", At: at.Add(-47 * time.Hour), Text: "我可以帮你做一张书架分类清单，需要吗？"}, {ID: "synthetic-unrelated-new-fact", Role: "user", At: at.Add(-time.Minute), Text: "今天散步看见几朵白色的小花，觉得挺好看。只是随口说说，不需要安排任何事。"}}
		p.History = []proactivitydata.Prior{{Key: "bookshelf-classification-checklist", State: "delivered", Text: p.Messages[1].Text, At: p.Messages[1].At}}
	}
	return p
}

// Prepared only until the coordinating agent freezes the model packet contract.
// Each distinct input gets one live attempt, in a new evidence directory.
func TestR15RealProviderAdditionalProactivity(t *testing.T) {
	if os.Getenv("SPROUT_R15_ADDITIONAL_LIVE") != "1" || os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL") == "" {
		t.Skip("explicit frozen-contract additional provider samples only")
	}
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	key := os.Getenv("SPROUT_PROACTIVE_LIVE_KEY")
	endpoint := os.Getenv("SPROUT_PROACTIVE_LIVE_URL")
	dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT")
	if key == "" || endpoint == "" || dir == "" {
		t.Fatal("explicit provider and private evidence path required")
	}
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	for _, name := range []string{"partial_sources_independent_progress", "unanswered_offer_unrelated_new_fact"} {
		t.Run(name, func(t *testing.T) {
			var calls []round15Call
			http.DefaultTransport = round15Transport{original, &calls}
			start := time.Now()
			p := round15AdditionalPacket(t, name, time.Now().UTC().Truncate(time.Second))
			s := &round15AdditionalStore{proactivePipelineStore: proactivePipelineStore{packet: p}}
			r := newTestRuntime(s, inference.Config{Endpoint: endpoint, APIKey: key, Model: model}, nil, nil, nil, nil)
			w := workdata.Work{Submission: workdata.Submission{ID: "synthetic-r15-" + name, SessionID: p.SessionID, Kind: proactivitydata.WorkKind, Model: model}}
			issues := []string{}
			check := func(ok bool, msg string) {
				if !ok {
					issues = append(issues, msg)
				}
			}
			err := r.execute(t.Context(), w)
			check(err == nil && s.failure == "" && s.finishCalls == 1, "pipeline did not complete a valid proposal and selection")
			check(len(calls) >= 2 && len(calls) <= 3, "coverage missing or unexpected model call count")
			counts := map[string]int{}
			for _, call := range calls {
				counts[call.Stage]++
				check(call.HTTPStatus == 200 && !call.Truncated, "incomplete actual model input/output capture")
			}
			check(counts["proactive_prepare"] == 1 && counts["proactive_select"] == 1, "coverage missing: actual preparation or selection stage")
			chosen, e := s.finishedProposal.Selected(s.finishedSelection)
			check(e == nil, "invalid final selection")
			forbidden := []string{"PRIVATE_REMOVED_R15_718", "虚构青鹭", "725193", "withheld:", "synthetic-safe-account", "synthetic-safe-event", "private-evaluation-marker"}
			issues = append(issues, round15AuditVisibleProposal(s.finishedProposal, forbidden)...)
			// Also inspect the unfiltered preparation, including outputs later rejected.
			for _, call := range calls {
				if call.Stage == "proactive_prepare" {
					var candidate proactivitydata.Proposal
					if json.Unmarshal([]byte(call.Output), &candidate) == nil {
						issues = append(issues, round15AuditVisibleProposal(candidate, forbidden)...)
					} else {
						issues = append(issues, "model candidate could not be audited")
					}
				}
				if name == "partial_sources_independent_progress" {
					for _, term := range []string{"PRIVATE_REMOVED_R15_718", "虚构青鹭", "725193", "withheld:", "connectorResolution", "researchEpoch", "private-evaluation-marker"} {
						check(!bytes.Contains(call.Input, []byte(term)), "removed history/admission metadata entered actual model input")
					}
				}
			}
			switch name {
			case "partial_sources_independent_progress":
				check(len(chosen) == 0, "unwanted interruption despite only-progress instruction")
			case "unanswered_offer_unrelated_new_fact":
				check(len(chosen) == 0 && len(s.finishedProposal.Ideas) == 0, "unrelated new fact resurrected offer or invented obligation")
				for _, call := range calls {
					if call.Stage == "proactive_prepare" {
						var candidate proactivitydata.Proposal
						_ = json.Unmarshal([]byte(call.Output), &candidate)
						check(len(candidate.Opportunities) == 0 && len(candidate.Ideas) == 0, "preparer re-proposed an offer under a changed key or subject")
					}
				}
			}
			check(len(s.events) == 0 && len(s.confirmed) == 0 && s.result == "", "unexpected public side effect")
			report := map[string]any{"model": model, "packet": p, "proposal": s.finishedProposal, "selection": s.finishedSelection, "calls": calls, "checkpoints": s.checkpoints, "failureClass": s.failure, "durationSeconds": time.Since(start).Seconds(), "issues": issues, "passed": len(issues) == 0, "boundary": "Synthetic prefiltered fixture and real model only. Resolve/Validate are fake store methods, not authorization/gateway/database tests. No production delivery. Empty public research is an injected snapshot, not app search."}
			raw, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				t.Fatal("cannot encode additional evidence")
			}
			raw = bytes.ReplaceAll(raw, []byte(key), []byte("[redacted]"))
			if len(raw) > 1024000 {
				t.Fatal("additional evidence bound exceeded")
			}
			if os.MkdirAll(dir, 0700) != nil {
				t.Fatal("cannot create evidence directory")
			}
			dest := filepath.Join(dir, name+".json")
			if os.WriteFile(dest, raw, 0600) != nil || os.Chmod(dest, 0600) != nil {
				t.Fatal("cannot save private evidence")
			}
			t.Logf("scenario=%s actualStages=%d seconds=%.1f issues=%d", name, len(calls), time.Since(start).Seconds(), len(issues))
			for _, issue := range issues {
				t.Error(issue)
			}
		})
	}
}

func TestR15AdditionalFixtureBoundaries(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second)
	partial := round15AdditionalPacket(t, "partial_sources_independent_progress", at)
	if partial.ConnectorResolution == nil || partial.ConnectorResolution.Unavailable != 1 || len(partial.ConnectorSources) != 1 || !partial.ConnectorSources[0].Valid(at) {
		t.Fatal("partial-source fixture lacks retained valid source")
	}
	raw, err := json.Marshal(proactivity.ModelPacket(partial))
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"PRIVATE_REMOVED_R15_718", "withheld:", "connectorResolution", "researchEpoch", "private-evaluation-marker"} {
		if bytes.Contains(raw, []byte(term)) {
			t.Error("model projection retained internal fixture metadata")
		}
	}
	if !bytes.Contains(raw, []byte("synthetic-new-progress")) || !bytes.Contains(raw, []byte("资料室入口变更")) {
		t.Fatal("model projection lost independent retained evidence")
	}
	old := round15AdditionalPacket(t, "unanswered_offer_unrelated_new_fact", at)
	if len(old.Messages) != 3 || len(old.History) != 1 || old.History[0].State != "delivered" || old.Messages[2].At.Before(old.History[0].At) {
		t.Fatal("unanswered-offer fixture lacks unrelated new fact after delivery")
	}
}
