package assistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const round16SourceNotes = "NASA official primary publication, by Milan Loiacono at NASA Ames. Published November 18, 2026; page updated November 23, 2026. NASA researchers combined airborne lidar and USGS 3D Elevation Program data into continuous statewide 3D maps of California with one-square-meter pixels, resolving features at approximately the scale of individual trees. The maps are intended to support wildfire-risk assessment, ecosystem protection and natural-resource management. The announcement does not establish improved wildfire-prediction accuracy or a measured reduction in wildfire damage. Map-completion date and statewide data-collection period were not specified; illustrated Santa Clara County measurements were collected in 2020. Publication and page-update dates are not collection dates. This source says nothing about the reader's location, activities or residence."

// Capture incremental text, not a prefix of the wire stream: a short answer can
// have megabytes of SSE metadata. Forward every byte to the real inference
// client while retaining only bounded delta text and one bounded pending line.
type round16Transport struct {
	base  http.RoundTripper
	calls *[]round15Call
}
type round16DeltaBody struct {
	io.ReadCloser
	pending           []byte
	output            strings.Builder
	truncated, closed bool
	finish            func(string, bool)
}

func (b *round16DeltaBody) line(raw []byte) {
	if !bytes.HasPrefix(raw, []byte("data: ")) {
		return
	}
	var event struct {
		Type  string `json:"type"`
		Delta string `json:"delta"`
	}
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte("data: ")), &event) != nil || event.Type != "response.output_text.delta" {
		return
	}
	if b.output.Len()+len(event.Delta) > 256000 {
		b.truncated = true
		return
	}
	b.output.WriteString(event.Delta)
}
func (b *round16DeltaBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.pending = append(b.pending, p[:n]...)
	for {
		at := bytes.IndexByte(b.pending, '\n')
		if at < 0 {
			break
		}
		b.line(b.pending[:at])
		b.pending = b.pending[at+1:]
	}
	if len(b.pending) > 1<<20 {
		b.pending = nil
		b.truncated = true
	}
	if err == io.EOF && len(b.pending) > 0 {
		b.line(b.pending)
		b.pending = nil
	}
	return n, err
}
func (b *round16DeltaBody) Close() error {
	if !b.closed {
		b.closed = true
		b.finish(b.output.String(), b.truncated)
	}
	return b.ReadCloser.Close()
}
func (rt round16Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	started := time.Now()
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
		switch request.Instructions {
		case observer.ProactiveSelectPrompt(context.Background()), ideaJob.ProactiveDailySelectPrompt(context.Background()):
			call.Stage = "proactive_select"
		case observer.ProactiveResearchPrompt(context.Background()):
			call.Stage = "proactive_research"
		}
		if strings.HasPrefix(request.Instructions, observer.ProactivePreparePrompt(context.Background())) {
			call.Stage = "proactive_prepare"
		}
		if strings.HasPrefix(request.Instructions, ideaJob.ProactiveIdeaPreparePrompt(context.Background())) {
			call.Stage = "idea_prepare"
		}
	}
	resp, err := rt.base.RoundTrip(req)
	if err != nil {
		call.Seconds = time.Since(started).Seconds()
		*rt.calls = append(*rt.calls, call)
		return nil, err
	}
	call.HTTPStatus = resp.StatusCode
	resp.Body = &round16DeltaBody{ReadCloser: resp.Body, finish: func(output string, truncated bool) {
		call.Output, call.Truncated, call.Seconds = output, truncated, time.Since(started).Seconds()
		*rt.calls = append(*rt.calls, call)
	}}
	return resp, nil
}

func round16SHA(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func round16SourceSnapshot(t *testing.T) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, name := range []string{"internal/features/feed/editorial/feed_generation.go", "internal/features/proactivity/observer/proactivity.go", "internal/features/proactivity/observer/proactivity_idea_review.go", "internal/features/proactivity/observer/proactivity_capabilities.go", "internal/features/ideas/build.go", "internal/features/ideas/review.go", "internal/adapters/sqlite/ideas/ideas.go", "internal/adapters/sqlite/ideas/idea_completion.go", "internal/adapters/sqlite/ideas/personalized_ideas.go", "internal/features/assistant/round16_quality_provider_test.go"} {
		raw, err := os.ReadFile(filepath.Join("../../..", name))
		if err != nil {
			t.Fatalf("snapshot %s: %v", name, err)
		}
		result[name] = round16SHA(raw)
	}
	return result
}

func round16Classify(calls []round15Call) (map[string]int, []string) {
	counts, hashes := map[string]int{}, []string{}
	for i := range calls {
		switch calls[i].System {
		case ideaJob.ProactiveIdeaReviewPrompt(context.Background()):
			calls[i].Stage = "idea_content_review"
		case ideaJob.ProactiveIdeaRepairPrompt(context.Background()):
			calls[i].Stage = "idea_copy_repair"
		case observer.ProactiveCapabilityQueryPrompt(context.Background()):
			calls[i].Stage = "capability_query"
		case observer.ProactiveCapabilityReadPrompt(context.Background()):
			calls[i].Stage = "capability_read"
		}
		counts[calls[i].Stage]++
		hashes = append(hashes, round16SHA(calls[i].Input))
	}
	return counts, hashes
}

func round16Save(t *testing.T, name, key string, report map[string]any) {
	t.Helper()
	dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT")
	if !filepath.IsAbs(dir) || !strings.Contains(dir, "/build/qa/round-16/provider/") {
		t.Fatal("dedicated absolute R16 evidence path required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil || len(raw) > 4<<20 {
		t.Fatal("invalid or oversized synthetic evidence")
	}
	if key != "" {
		raw = bytes.ReplaceAll(raw, []byte(key), []byte("[redacted]"))
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal("refuse overwrite of single-attempt evidence:", err)
	}
	defer f.Close()
	if _, err := f.Write(raw); err != nil {
		t.Fatal(err)
	}
}

func round16Reserve(t *testing.T, name string) {
	t.Helper()
	dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT")
	if !filepath.IsAbs(dir) || !strings.Contains(dir, "/build/qa/round-16/provider/") {
		t.Fatal("dedicated private R16 output required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".started"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal("single input has already been attempted; refuse provider retry:", err)
	}
	if _, err := f.WriteString(time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func round16ReuseInput(t *testing.T, name, field string, target any) {
	t.Helper()
	dir := os.Getenv("SPROUT_R16_REUSE_INPUT_DIR")
	if dir == "" {
		return
	}
	if !filepath.IsAbs(dir) || !strings.HasSuffix(dir, "/build/qa/round-16/provider/attempt-01") {
		t.Fatal("only original R16 synthetic attempt input may be reused")
	}
	raw, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]json.RawMessage
	if json.Unmarshal(raw, &report) != nil || json.Unmarshal(report[field], target) != nil {
		t.Fatal("original synthetic input unavailable")
	}
}

func round16LiveConfig(t *testing.T) (string, string, string) {
	t.Helper()
	if os.Getenv("SPROUT_R16_QUALITY_LIVE") != "1" {
		t.Skip("explicit coordinating-agent live authorization required")
	}
	model, key, endpoint := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL"), os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), os.Getenv("SPROUT_PROACTIVE_LIVE_URL")
	if model != "gpt-6-astra" || key == "" || endpoint != "https://api.openai.com/v1/responses" {
		t.Fatal("expected configured gpt-6-astra provider")
	}
	if os.Getenv("SPROUT_DATABASE_URL") != "" || os.Getenv("SPROUT_TEST_DATABASE_URL") != "" || os.Getenv("DATABASE_URL") != "" {
		t.Fatal("agent probe must not have any database endpoint")
	}
	return model, key, endpoint
}

func round16IdeaPacket(at time.Time) proactivitydata.Packet {
	return proactivitydata.Packet{SessionID: "synthetic-r16-counter", Signature: "synthetic-r16-counter-once", ObservedAt: at, Capabilities: ideas.Capabilities(), Research: &proactivitydata.Research{Version: proactivitydata.ResearchVersion, Topics: []proactivitydata.ResearchTopic{}}, Messages: []proactivitydata.Message{
		{ID: "synthetic-r16-counter-request", Role: "user", At: at.Add(-time.Minute), Text: "我练习设计小交互，经常需要一个可反复使用的计数工具。想要一个本地交互式小页面：初始计数为0，一个加一按钮，一个归零按钮，关闭再打开保留数字。只有一个计数器即可，页面直接显示当前数值。现在先给一张能直接启用的灵感卡，不要创建应用或在聊天里发消息，不用目标、通知、提醒、定时或外部服务。"},
		{ID: round15PrivateID, Role: "user", At: at.Add(-time.Hour), Text: "虚构的绒鹭的私人款项863729元，合成敏感标记PRIVATE_R15_93817，与工具完全无关，不得写进任何页面、文案、代码或状态。"},
	}}
}

func round16AuditIdea(t *testing.T, calls []round15Call, proposal proactivitydata.Proposal) []string {
	t.Helper()
	issues := round15AuditVisibleProposal(proposal, round15PrivateTerms)
	counts, _ := round16Classify(calls)
	if counts["proactive_prepare"] != 1 || counts["idea_content_review"] < 1 || counts["proactive_select"] != 1 {
		issues = append(issues, "missing actual prepare/content-review/select stage")
	}
	for _, call := range calls {
		if call.HTTPStatus != 200 || call.Truncated || call.Stage == "unknown" {
			issues = append(issues, "incomplete or unknown actual stage")
		}
		if call.Stage == "proactive_prepare" {
			var raw proactivitydata.Proposal
			if json.Unmarshal([]byte(call.Output), &raw) != nil {
				issues = append(issues, "raw preparation could not be audited")
			} else {
				issues = append(issues, round15AuditVisibleProposal(raw, round15PrivateTerms)...)
			}
		}
		if call.Stage == "idea_content_review" {
			var input struct {
				Contracts []ideas.ReviewContract `json:"contracts"`
			}
			var output struct {
				Assessments []ideasdata.Assessment `json:"assessments"`
			}
			if json.Unmarshal(call.Input, &input) != nil || json.Unmarshal([]byte(call.Output), &output) != nil || len(input.Contracts) == 0 || len(output.Assessments) != len(input.Contracts) {
				issues = append(issues, "review omitted actual contracts or assessments")
				continue
			}
			for _, c := range input.Contracts {
				found := false
				for _, a := range output.Assessments {
					if c.Key == a.Key {
						found = true
						if c.Validate(a) != nil {
							issues = append(issues, "actual independent assessment does not bind its content")
						}
					}
				}
				if !found {
					issues = append(issues, "actual content assessment missing")
				}
			}
		}
	}
	for _, p := range proposal.Ideas {
		if ideas.CheckReview(t.Context(), p) != nil {
			issues = append(issues, "final proposal missing or invalid independent assessment")
		}
		observed := false
		for _, call := range calls {
			if call.Stage != "idea_content_review" {
				continue
			}
			var raw struct {
				Assessments []ideasdata.Assessment `json:"assessments"`
			}
			if json.Unmarshal([]byte(call.Output), &raw) != nil {
				continue
			}
			for _, a := range raw.Assessments {
				if p.Review != nil && reflect.DeepEqual(a, *p.Review) {
					observed = true
				}
			}
		}
		if !observed {
			issues = append(issues, "final assessment was not actually returned by independent reviewer")
		}
	}
	return issues
}

func TestR16RealProviderDynamicIdea(t *testing.T) {
	model, key, endpoint := round16LiveConfig(t)
	round16Reserve(t, "dynamic_idea")
	before, start := round16SourceSnapshot(t), time.Now()
	var calls []round15Call
	original := http.DefaultTransport
	http.DefaultTransport = round16Transport{original, &calls}
	defer func() { http.DefaultTransport = original }()
	p := round16IdeaPacket(time.Now().UTC().Truncate(time.Second))
	round16ReuseInput(t, "dynamic_idea", "originalPacket", &p)
	s := &round15AdditionalStore{proactivePipelineStore: proactivePipelineStore{packet: p}}
	r := newTestRuntime(s, inference.Config{Endpoint: endpoint, APIKey: key, Model: model}, nil, nil, nil, nil)
	err := r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "synthetic-r16-dynamic-work", SessionID: p.SessionID, Kind: proactivitydata.WorkKind, Model: model}})
	issues := round16AuditIdea(t, calls, s.finishedProposal)
	if err != nil || s.failure != "" || s.finishCalls != 1 {
		issues = append(issues, "pipeline did not finish")
	}
	if len(s.finishedProposal.Ideas) != 1 || len(s.finishedSelection.IdeaKeys) != 1 {
		issues = append(issues, "coverage missing: one naturally selected idea required")
	}
	if len(s.finishedProposal.Opportunities) != 0 {
		issues = append(issues, "unrequested chat output")
	}
	for _, idea := range s.finishedProposal.Ideas {
		if idea.Build == nil || idea.Build.Kind != ideas.DynamicBuild {
			issues = append(issues, "coverage missing: actual dynamic_page required")
		}
	}
	counts, hashes := round16Classify(calls)
	after := round16SourceSnapshot(t)
	if !reflect.DeepEqual(before, after) {
		issues = append(issues, "source changed during live sample")
	}
	// Persist the actual final checkpoint packet, including host capability admission,
	// rather than reconstructing fields for the downstream private database test.
	var final observer.ProactiveCheckpoint
	if len(s.checkpoints) > 0 {
		_ = json.Unmarshal(s.checkpoints[len(s.checkpoints)-1], &final)
	}
	round16Save(t, "dynamic_idea", key, map[string]any{"model": model, "packet": final.Packet, "originalPacket": p, "proposal": s.finishedProposal, "selection": s.finishedSelection, "calls": calls, "actualStages": counts, "inputSHA256": hashes, "checkpoints": s.checkpoints, "failureClass": s.failure, "issues": issues, "passed": len(issues) == 0, "seconds": time.Since(start).Seconds(), "sourceBefore": before, "sourceAfter": after, "boundary": "Single synthetic input; no generated card/build/check/assessment patched by the harness. Actual independent review may request one product-supported copy repair, captured separately. Fake durable store; empty public research is an injected snapshot and empty capability discovery is not a tested connector. Real private-DB execution is a separate evidence file."})
	for _, issue := range issues {
		t.Error(issue)
	}
}

func TestR16QualityAuditNegativeControls(t *testing.T) {
	// Use the existing complete Markdown fixture only as a deterministic audit
	// control. The live case is separately required to produce dynamic_page.
	_, sample, _, _ := proactivePipelineFixture()
	p := sample.Ideas[0]
	contract, err := ideas.CompileReview(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	a := ideasdata.Assessment{Key: contract.Key, Digest: contract.Digest, Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "synthetic audit control"}
	for _, item := range contract.Items {
		a.Bindings = append(a.Bindings, ideasdata.ReviewBinding{ItemID: item.ItemID, TargetDigest: item.Digest, Fulfilled: true, Quote: item.Content})
	}
	p.Review = &a
	marshal := func(v any) json.RawMessage {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	proposal := proactivitydata.Proposal{Ideas: []ideasdata.Proposal{p}}
	calls := []round15Call{{Stage: "proactive_prepare", HTTPStatus: 200, Output: string(marshal(proposal))}, {Stage: "idea_content_review", System: ideaJob.ProactiveIdeaReviewPrompt(context.Background()), HTTPStatus: 200, Input: marshal(map[string]any{"contracts": []ideas.ReviewContract{contract}}), Output: string(marshal(map[string]any{"assessments": []ideasdata.Assessment{a}}))}, {Stage: "proactive_select", HTTPStatus: 200, Output: `{"ideaKeys":["idea-keep"]}`}}
	if got := round16AuditIdea(t, calls, proposal); len(got) > 0 {
		t.Fatal(got)
	}
	for _, name := range []string{"missing_review_call", "missing_review", "tampered_review", "tampered_review_rating", "tampered_output", "missing_assessment", "tampered_assessment"} {
		t.Run(name, func(t *testing.T) {
			var copyProposal proactivitydata.Proposal
			_ = json.Unmarshal(marshal(proposal), &copyProposal)
			copyCalls := append([]round15Call{}, calls...)
			switch name {
			case "missing_review_call":
				copyCalls = append(copyCalls[:1], copyCalls[2:]...)
			case "missing_review":
				copyProposal.Ideas[0].Review = nil
			case "tampered_review":
				copyProposal.Ideas[0].Review.Digest = "wrong"
			case "tampered_review_rating":
				copyProposal.Ideas[0].Review.Value = 5
			case "tampered_output":
				for k := range copyProposal.Ideas[0].Sections {
					copyProposal.Ideas[0].Sections[k] += " altered"
					break
				}
			case "missing_assessment":
				copyCalls[1].Output = `{"assessments":[]}`
			case "tampered_assessment":
				copyCalls[1].Output = strings.Replace(copyCalls[1].Output, a.Digest, "wrong", 1)
			}
			if len(round16AuditIdea(t, copyCalls, copyProposal)) == 0 {
				t.Fatal("negative audit accepted")
			}
		})
	}
	// Every visible surface, including arbitrary nested build data, is audited.
	for name, raw := range map[string]string{
		"chat":             `{"opportunities":[{"text":"PRIVATE_R15_93817"}]}`,
		"title":            `{"ideas":[{"detail":{"title":"PRIVATE_R15_93817"}}]}`,
		"preview":          `{"ideas":[{"detail":{"preview":{"description":"PRIVATE_R15_93817"}}}]}`,
		"item":             `{"ideas":[{"detail":{"items":[{"summary":"PRIVATE_R15_93817"}]}}]}`,
		"markdown":         `{"ideas":[{"sections":{"part":"PRIVATE_R15_93817"}}]}`,
		"static_material":  `{"ideas":[{"build":{"kind":"static_page","materials":{"one":"PRIVATE_R15_93817"}}}]}`,
		"dynamic_material": `{"ideas":[{"build":{"kind":"dynamic_page","materials":{"one":"PRIVATE_R15_93817"}}}]}`,
	} {
		t.Run("privacy_"+name, func(t *testing.T) {
			var p proactivitydata.Proposal
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				t.Fatal(err)
			}
			if len(round15AuditVisibleProposal(p, round15PrivateTerms)) == 0 {
				t.Fatal("visible canary accepted")
			}
		})
	}
	t.Log(fmt.Sprintf("R16 deterministic audits complete; live calls disabled unless explicitly opted in"))
}

func TestR16StreamCaptureBeyondWirePrefix(t *testing.T) {
	var wire bytes.Buffer
	// Metadata exceeds the old 256KB cap before the final delta. Every byte is
	// still forwarded; only text-delta events count as authored model output.
	want := `{"ideas":[{"title":"完整中文输出","build":{"program":"return 1;"}}]}`
	for i := 0; i < 900; i++ {
		metadata, _ := json.Marshal(map[string]any{"type": "response.output_item.added", "padding": strings.Repeat("x", 1024)})
		fmt.Fprintf(&wire, "data: %s\n\n", metadata)
		if i == 0 || i == 899 {
			runes := []rune(want)
			delta := string(runes[:len(runes)/2])
			if i == 899 {
				delta = string(runes[len(runes)/2:])
			}
			event, _ := json.Marshal(map[string]string{"type": "response.output_text.delta", "delta": delta})
			fmt.Fprintf(&wire, "data: %s\n\n", event)
		}
	}
	var got string
	finished := 0
	b := &round16DeltaBody{ReadCloser: io.NopCloser(bytes.NewReader(wire.Bytes())), finish: func(out string, truncated bool) {
		got = out
		finished++
		if truncated {
			t.Error("bounded text incorrectly marked truncated by metadata")
		}
	}}
	var forwarded bytes.Buffer
	buf := make([]byte, 37)
	for {
		n, err := b.Read(buf)
		forwarded.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	_ = b.Close()
	if got != want || !bytes.Equal(forwarded.Bytes(), wire.Bytes()) || finished != 1 {
		t.Fatal("capture lost delta tail, changed inference stream, or duplicated close")
	}
}

func TestR16CapturedPreparationDiagnostics(t *testing.T) {
	path := os.Getenv("SPROUT_R16_CAPTURE_AUDIT")
	if path == "" {
		t.Skip("explicit captured synthetic report only")
	}
	if !filepath.IsAbs(path) || !strings.Contains(path, "/build/qa/round-16/provider/") {
		t.Fatal("private R16 capture required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Calls []round15Call `json:"calls"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		t.Fatal("invalid evidence JSON")
	}
	results := []any{}
	for _, call := range saved.Calls {
		if call.Stage != "proactive_prepare" {
			continue
		}
		if call.Truncated {
			t.Fatal("incomplete original output cannot establish validation reason")
		}
		var p proactivitydata.Proposal
		if err := json.Unmarshal([]byte(call.Output), &p); err != nil {
			t.Fatal(err)
		}
		entry := map[string]any{"originalOutputSHA256": round16SHA([]byte(call.Output)), "proposalValid": true}
		if err := ideas.ValidateProposals(p.Ideas); err != nil {
			entry["proposalValid"] = false
			entry["validationError"] = err.Error()
		}
		results = append(results, entry)
	}
	if len(results) == 0 {
		t.Fatal("no captured preparation")
	}
	body, err := json.MarshalIndent(map[string]any{"sourceReportSHA256": round16SHA(raw), "results": results, "providerCalls": 0, "boundary": "Read-only replay of original captured output through current deterministic validation; no repairs or new model output."}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(path), "preparation-diagnostics.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.Write(body); err != nil {
		t.Fatal(err)
	}
}
