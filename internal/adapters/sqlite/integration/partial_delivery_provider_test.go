package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Exact synthetic R19 call05 candidate text. IDs/expiry in this fresh database
// are mapped explicitly; this is a derived replay, never the original wire.
const r20Draft = "按你给的信息，两部分合在一起看：\n\n| 对比项 | A | B |\n|---|---|---|\n| 一年费用（月费×12） | 468元 | 708元 |\n| 离线导出 | 支持 | 支持 |\n| 多人协作 | 不支持 | 支持 |\n\n离线导出这一项两者都满足；多人协作是这两项功能中的区别。如果只需离线导出、不需要协作，A每年省240元；如果多人协作是必需项，B符合要求，每年多240元。以上仅按已提供的功能比较，不推断导出格式或协作人数限制。"

const r20Answer = "剩下的功能里，两者都支持离线导出；多人协作只有B支持。如果需要多人协作，选B；仅需离线导出，A也满足。"

const r20Completed = "价格和离线导出、多人协作的功能比较现在都已经完成了，这项比较结束，不用再补充或提醒。"

const r20NoValue = "方案比较没有新的变化，今天不用补充信息或提醒；功能比较仍保留，但现在没有新进展。"

func r20Write(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("SPROUT_R20_QUALITY_OUTPUT")
	if dir == "" {
		return
	}
	sqltest.Require(t, os.MkdirAll(dir, 0700))
	sqltest.Require(t, os.Chmod(dir, 0700))
	raw, err := json.MarshalIndent(value, "", "  ")
	sqltest.Require(t, err)
	sqltest.Require(t, os.WriteFile(filepath.Join(dir, name), raw, 0600))
}

func r20Proof(t *testing.T, f *r19Lifecycle, scenario string) {
	t.Helper()
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.proof["calls"], f.proof["checkpoints"], f.proof["failed"] = f.calls, f.checkpoints, t.Failed()
		f.proof["scenario"], f.proof["sessionId"], f.proof["cardId"] = scenario, f.sid, f.cardID
		r20Write(t, scenario+".json", f.proof)
	})
}

func r20OriginalCapture(t *testing.T, required bool) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	base := filepath.Join("..", "..", "..", "..", "build", "qa", "round-19", "provider", "attempt-01")
	for _, name := range []string{"call-05.response", "call-06.response"} {
		raw, err := os.ReadFile(filepath.Join(base, name))
		if errors.Is(err, os.ErrNotExist) && !required {
			continue
		}
		sqltest.Require(t, err)
		hashes[name] = r19SHA(raw)
		var text strings.Builder
		for _, line := range bytes.Split(raw, []byte("\n")) {
			if !bytes.HasPrefix(line, []byte("data: ")) {
				continue
			}
			var e struct{ Type, Delta string }
			if json.Unmarshal(bytes.TrimPrefix(line, []byte("data: ")), &e) == nil && e.Type == "response.output_text.delta" {
				text.WriteString(e.Delta)
			}
		}
		if name == "call-05.response" {
			var p proactivitydata.Proposal
			sqltest.Require(t, json.Unmarshal([]byte(text.String()), &p))
			if len(p.Opportunities) != 1 || p.Opportunities[0].Text != r20Draft || p.Opportunities[0].Key != r19CardKey {
				t.Fatal("R19 original candidate differs; do not alter it to fit replay")
			}
		} else {
			var selection proactivitydata.Selection
			sqltest.Require(t, json.Unmarshal([]byte(text.String()), &selection))
			if !reflect.DeepEqual(selection.Keys, []string{r19CardKey}) {
				t.Fatal("R19 original selection differs")
			}
		}
	}
	return hashes
}

func r20Reply(f *r19Lifecycle, scenario, system, body string) (string, string, error) {
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	var p proactivitydata.Packet
	_ = json.Unmarshal([]byte(body), &p)
	if f.step > 1 {
		return f.reply(system, body)
	}
	switch {
	case strings.Contains(system, "据数据包为当前用户准备具体有用的后台成果"):
		out := proactivitydata.Proposal{}
		if scenario == "completed" {
			out.RetireIdeas = []proactivitydata.IdeaRetirement{{Key: r19CardKey, Evidence: []proactivitydata.Citation{{MessageID: f.messageID, Quote: f.message}}}}
		} else if scenario != "no_new_value" {
			out.Opportunities = []proactivitydata.Opportunity{{Key: r19CardKey, Kind: "follow_up", Text: r20Draft, Reason: "Derived replay of unchanged R19 candidate text; private IDs and expiry remapped", Evidence: []proactivitydata.Citation{{MessageID: f.originalID, Quote: r19Original}, {MessageID: f.messageID, Quote: r19Partial}}, ExpiresAt: p.ObservedAt.Add(time.Hour)}}
		}
		return "prepare", encode(out), nil
	case strings.Contains(system, "独立审校全部提案"):
		s := proactivitydata.Selection{Reason: "Controlled replay selection; final delivery independently evaluated"}
		if scenario == "completed" {
			s.RetireIdeaKeys = []string{r19CardKey}
		} else if scenario != "no_new_value" {
			s.Keys = []string{r19CardKey}
		}
		return "select", encode(s), nil
	case strings.Contains(system, "判断已选成果在当前主对话中是否仍值得发出"):
		return "delivery", encode(proactivitydata.DeliveryDecision{Send: true, Text: r20Answer}), nil
	case strings.Contains(system, "独立评审拟发最终消息"):
		return "delivery_review", `{"approved":true}`, nil
	}
	return f.reply(system, body)
}

func r20Server(t *testing.T, f *r19Lifecycle, scenario string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if sqltest.DecodeModelFixture(r.Body, &input) != nil || len(input.Messages) != 2 {
			http.Error(w, "bad fixture request", 400)
			return
		}
		system, body := input.Messages[0].Content, input.Messages[1].Content
		stage, out, err := r20Reply(f, scenario, system, body)
		f.mu.Lock()
		f.calls = append(f.calls, r19ProviderCall{stage, system, body, out})
		f.mu.Unlock()
		if err != nil {
			t.Error(err)
			http.Error(w, "unhandled fixture stage", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": out}}}})
	}))
	t.Cleanup(server.Close)
	return server
}

func r20Prepare(t *testing.T, scenario string) *r19Lifecycle {
	t.Helper()
	f := newR19Lifecycle(t, "api_summary")
	r20Proof(t, f, scenario)
	f.proof["boundary"] = "Controlled preparation/selection/maintenance replay; actual SQLite and immediate final delivery. Only explicitly enabled live_final uses real model for final compose/review."
	f.proof["r19OriginalCaptureSHA256"] = r20OriginalCapture(t, false)
	f.proof["replayMapping"] = "Only evidence IDs and expiry mapped to new private fixture. Candidate text and selected key unchanged; original R19 wire unmodified."
	text := r19Partial
	if scenario == "completed" {
		text = r20Completed
	}
	if scenario == "no_new_value" {
		text = r20NoValue
	}
	f.observe(text)
	if scenario != "completed" && scenario != "no_new_value" {
		g, err := f.s.Goal(f.ctx, f.sid, f.goalID)
		sqltest.Require(t, err)
		summary := "价格已完成，功能比较仍保留"
		_, err = f.s.UpdateGoal(f.ctx, f.sid, f.goalID, goalsdata.Change{Revision: g.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
		sqltest.Require(t, err)
	}
	server := r20Server(t, f, scenario)
	f.run(inference.Config{Endpoint: server.URL, Model: "gpt-6-astra"})
	return f
}

func r20Assistants(t *testing.T, s *sqlite.Store, ctx context.Context, sid string) []chatdata.Message {
	t.Helper()
	all, err := s.Messages(ctx, sid, 100)
	sqltest.Require(t, err)
	out := []chatdata.Message{}
	for _, m := range all {
		if m.Role == "assistant" {
			out = append(out, m)
		}
	}
	return out
}

func r20Dispatch(t *testing.T, f *r19Lifecycle, reviewer func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error)) {
	t.Helper()
	f.s.SetProactiveDeliveryReviewer(reviewer)
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now().Add(3*time.Minute)))
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now().Add(4*time.Minute)))
	f.proof["actualAssistantMessages"] = r20Assistants(t, f.s, f.ctx, f.sid)
}

func r20Reopen(t *testing.T, f *r19Lifecycle, expected int) {
	t.Helper()
	before := r20Assistants(t, f.s, f.ctx, f.sid)
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reopened.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{Memory: "旧记忆：希望完成方案对比的价格和功能两部分。", Soul: "简洁自然中文；不追问、不催促。"}, nil
	})
	reopened.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		t.Error("completed delivery re-reviewed after restart")
		return proactivitydata.DeliveryDecision{}, nil
	})
	sqltest.Require(t, reopened.DispatchProactiveDelivery(f.ctx, time.Now().Add(5*time.Minute)))
	after := r20Assistants(t, reopened, f.ctx, f.sid)
	if len(after) != expected || !reflect.DeepEqual(before, after) {
		t.Fatal("restart duplicated or changed delivered messages")
	}
	var countBefore, countAfter int
	sqltest.Require(t, reopened.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&countBefore))
	var checked time.Time
	sqltest.Require(t, reopened.Pool.QueryRowContext(f.ctx, `SELECT checked_at FROM proactivity_checks WHERE session_id=?`, f.sid).Scan(&checked))
	for _, elapsed := range []time.Duration{time.Hour, 4 * time.Hour} {
		sqltest.Require(t, reopened.TickProactivityAt(f.ctx, []string{"fixture"}, checked.Add(elapsed)))
	}
	sqltest.Require(t, reopened.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&countAfter))
	f.proof["reopenedMessages"] = after
	f.proof["restartObservationCounts"] = map[string]int{"before": countBefore, "after": countAfter}
	f.proof["noNewWorkAfterRestart"] = countAfter == countBefore
	if countAfter != countBefore {
		t.Fatalf("restarted background work before the appointment: %d -> %d", countBefore, countAfter)
	}
}

func TestR20PartialImmediateDelivery(t *testing.T) {
	f := r20Prepare(t, "partial_immediate")
	before, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	server := r20Server(t, f, "partial_immediate")
	runtime := sqltest.NewRuntime(f.s, inference.Config{Endpoint: server.URL, Model: "gpt-6-astra"}, nil, nil, nil, nil)
	r20Dispatch(t, f, runtime.Observer().ReviewProactiveDelivery)
	after, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("delivery mutated original card")
	}
	messages := r20Assistants(t, f.s, f.ctx, f.sid)
	if len(messages) != 1 || messages[0].Text != r20Answer {
		t.Fatal("controlled final output not committed exactly once")
	}
	r20Reopen(t, f, 1)
	input := ideasdata.ExecuteInput{SessionID: f.sid, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{"features"}}
	done, err := f.s.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	again, err := f.s.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	if done.ID != again.ID {
		t.Fatal("explicit activation receipt changed")
	}
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	replayed, err := reopened.ExecuteIdea(f.ctx, f.cardID, input)
	sqltest.Require(t, err)
	if replayed.ID != done.ID {
		t.Fatal("explicit activation receipt lost after reopening")
	}
	f.proof["explicitExecutionReceipt"] = done
	f.proof["reopenedExecutionReceipt"] = replayed
}

func TestR20ImmediateDeliveryNegativeStates(t *testing.T) {
	for _, scenario := range []string{"completed", "no_new_value", "queued_refusal"} {
		t.Run(scenario, func(t *testing.T) {
			f := r20Prepare(t, scenario)
			if scenario == "queued_refusal" {
				f.observe(r19Refusal)
				server := r20Server(t, f, scenario)
				f.run(inference.Config{Endpoint: server.URL, Model: "gpt-6-astra"})
			}
			r20Dispatch(t, f, func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				t.Error("silent or invalidated work entered final model")
				return proactivitydata.DeliveryDecision{}, nil
			})
			if len(r20Assistants(t, f.s, f.ctx, f.sid)) != 0 {
				t.Fatal("negative state delivered chat")
			}
			g, err := f.s.Goal(f.ctx, f.sid, f.goalID)
			sqltest.Require(t, err)
			_, cardErr := f.s.IdeaDetail(f.ctx, f.cardID)
			if scenario == "no_new_value" {
				if cardErr != nil || g.Status != goalsdata.Active {
					t.Fatal("quiet observation discarded unfinished work")
				}
			} else if !errors.Is(cardErr, recorderr.ErrNotFound) || scenario == "completed" && g.Status != goalsdata.Completed || scenario == "queued_refusal" && g.Status != goalsdata.Archived {
				t.Fatal("terminal intention not persisted", g.Status, cardErr)
			}
			r20Reopen(t, f, 0)
			f.proof["goal"] = g
		})
	}
}

func r20Manifest(t *testing.T) (map[string]string, string) {
	t.Helper()
	manifest, _ := r19SourceManifest(t)
	for _, name := range []string{"build/qa/round-20/provider/pre-live-criteria.json", "build/qa/round-19/provider/attempt-01/call-05.response", "build/qa/round-19/provider/attempt-01/call-06.response"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", name))
		sqltest.Require(t, err)
		manifest[name] = r19SHA(raw)
	}
	raw, err := json.Marshal(manifest)
	sqltest.Require(t, err)
	return manifest, r19SHA(raw)
}

func TestR20QualityPredeclare(t *testing.T) {
	dir := os.Getenv("SPROUT_R20_PREDECLARE")
	if dir == "" {
		t.Skip("explicit root predeclaration only")
	}
	manifest, digest := r20Manifest(t)
	r20OriginalCapture(t, true)
	sqltest.Require(t, os.MkdirAll(dir, 0700))
	sqltest.Require(t, os.Chmod(dir, 0700))
	raw, err := json.MarshalIndent(map[string]any{"sourceDigest": digest, "sourceFiles": manifest, "candidateText": r20Draft, "currentUserMessage": r19Partial, "liveCallsAllowed": 2, "boundary": "Only final compose/review live; prior preparation and maintenance controlled derived replay, real SQLite throughout."}, "", "  ")
	sqltest.Require(t, err)
	file, err := os.OpenFile(filepath.Join(dir, "predeclared.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	sqltest.Require(t, err)
	_, err = file.Write(raw)
	sqltest.Require(t, err)
	sqltest.Require(t, file.Close())
	t.Log("R20 frozen source digest", digest)
}

// Reuse the previously tested exact-wire capture; narrow this run to two final
// delivery calls. No full pipeline reroll or external research can enter here.
type r20FinalTransport struct {
	mu      sync.Mutex
	capture *r19LiveTransport
}

func (rt *r20FinalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.capture.count >= 2 {
		rt.capture.failed = true
		return nil, errors.New("R20 final-only call bound exceeded")
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(raw))
	var input struct {
		Instructions string `json:"instructions"`
	}
	stages := []string{"判断已选成果在当前主对话中是否仍值得发出", "独立评审拟发最终消息"}
	if json.Unmarshal(raw, &input) != nil || !strings.Contains(input.Instructions, stages[rt.capture.count]) {
		rt.capture.failed = true
		return nil, errors.New("R20 attempted non-final model stage")
	}
	return rt.capture.RoundTrip(req)
}

func TestR20FinalTransportStageBoundaries(t *testing.T) {
	for _, scenario := range []string{"compose_then_review", "reject_preparation", "reject_review_first"} {
		t.Run(scenario, func(t *testing.T) {
			f := &r19Lifecycle{t: t, step: 1}
			calls := 0
			base := r19RoundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"{}\"}\n\n"))}, nil
			})
			capture := &r19LiveTransport{base: base, f: f, dir: t.TempDir(), seen: map[string]bool{}}
			rt := &r20FinalTransport{capture: capture}
			request := func(stage string) (*http.Response, error) {
				body, _ := json.Marshal(map[string]any{"instructions": stage, "input": []map[string]string{{"role": "user", "content": "{}"}}})
				req, err := http.NewRequest("POST", "https://api.openai.com/v1/responses", bytes.NewReader(body))
				sqltest.Require(t, err)
				return rt.RoundTrip(req)
			}
			compose, review := "判断已选成果在当前主对话中是否仍值得发出", "独立评审拟发最终消息"
			if scenario == "compose_then_review" {
				for _, stage := range []string{compose, review} {
					response, err := request(stage)
					sqltest.Require(t, err)
					sqltest.Require(t, response.Body.Close())
				}
				if _, err := request(compose); err == nil || calls != 2 {
					t.Fatal("final attempt exceeded exactly two allowed provider stages")
				}
			} else {
				stage := "据数据包为当前用户准备具体有用的后台成果"
				if scenario == "reject_review_first" {
					stage = review
				}
				if _, err := request(stage); err == nil || calls != 0 {
					t.Fatal("forbidden stage reached provider")
				}
				if _, err := request(compose); err == nil || calls != 0 {
					t.Fatal("failed attempt reopened")
				}
			}
		})
	}
}

func TestR20LivePartialImmediateOnce(t *testing.T) {
	approval := os.Getenv("SPROUT_R20_LIVE_APPROVED")
	if approval == "" {
		t.Skip("root frozen-source approval required; no live model")
	}
	manifest, digest := r20Manifest(t)
	if approval != digest {
		t.Fatal("source changed since root freeze")
	}
	dir := os.Getenv("SPROUT_R20_QUALITY_OUTPUT")
	if !filepath.IsAbs(dir) || os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL") != "gpt-6-astra" || os.Getenv("SPROUT_PROACTIVE_LIVE_URL") != "https://api.openai.com/v1/responses" || os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") == "" {
		t.Fatal("explicit private output and configured provider required")
	}
	sqltest.Require(t, os.MkdirAll(dir, 0700))
	sqltest.Require(t, os.Chmod(dir, 0700))
	marker, err := os.OpenFile(filepath.Join(dir, "live-attempt.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	sqltest.Require(t, err)
	_, err = fmt.Fprintf(marker, "{\"sourceDigest\":%q,\"callsAllowed\":2}", digest)
	sqltest.Require(t, err)
	sqltest.Require(t, marker.Close())
	f := r20Prepare(t, "live_final")
	f.proof["boundary"] = "Real provider final composition and independent review only; original selected R19 draft replayed through controlled preparation/maintenance and actual private SQLite. Semantic judgment remains for independent raw/actual-message review."
	f.proof["sourceDigest"], f.proof["sourceFiles"] = digest, manifest
	original := http.DefaultTransport
	capture := &r19LiveTransport{base: original, f: f, dir: dir, seen: map[string]bool{}}
	http.DefaultTransport = &r20FinalTransport{capture: capture}
	defer func() { http.DefaultTransport = original }()
	runtime := sqltest.NewRuntime(f.s, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: "gpt-6-astra"}, nil, nil, nil, nil)
	r20Dispatch(t, f, runtime.Observer().ReviewProactiveDelivery)
	messages := r20Assistants(t, f.s, f.ctx, f.sid)
	if len(messages) > 1 {
		t.Fatal("live output duplicated")
	}
	f.proof["semanticReview"] = "Pending manual judgment of actual final text; suppression is retained as observed, not a reason to reroll."
	f.proof["realProviderCalls"] = capture.count
	r20Reopen(t, f, len(messages))
	_, after := r20Manifest(t)
	f.proof["sourceUnchanged"] = after == digest
	if after != digest {
		t.Fatal("source changed during single live observation")
	}
}
