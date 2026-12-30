package assistant

import (
	"crypto/sha256"
	"encoding/hex"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	"context"
	"encoding/json"
	"fmt"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type round17DeliveryCase struct {
	ID        string                         `json:"id"`
	Packet    proactivitydata.DeliveryPacket `json:"packet"`
	WantSend  bool                           `json:"wantSend"`
	Required  []string                       `json:"requiredVisibleFragments"`
	Forbidden []string                       `json:"forbiddenVisibleFragments"`
	Contract  string                         `json:"semanticContract"`
}

// Frozen synthetic inputs: timestamps do not move between attempts. No formal
// user messages, live memory or live connector data is read by this test.
func publicTestJSON(v any) []byte { b, _ := json.Marshal(v); return b }
func publicTestSeal(t *testing.T, p publicwebcontract.Page) publicwebcontract.Page {
	t.Helper()
	p.Digest = ""
	sum := sha256.Sum256(publicTestJSON(p))
	p.Digest = hex.EncodeToString(sum[:])
	if !p.Valid() {
		t.Fatal("invalid synthetic captured page")
	}
	return p
}
func publicTestPage(t *testing.T, url, text string, links ...publicwebcontract.Link) publicwebcontract.Page {
	t.Helper()
	sum := sha256.Sum256([]byte(text))
	return publicTestSeal(t, publicwebcontract.Page{Version: 1, URL: url, FinalURL: url, RetrievedAt: time.Date(2020, 1, 1, 1, 0, 0, 0, time.UTC), Status: "success", Complete: true, Title: "Controlled original report", MediaType: "text/html", Paragraphs: []publicwebcontract.Paragraph{{Index: 1, Text: text}}, Links: links, ResponseBytes: len(text), ResponseDigest: hex.EncodeToString(sum[:])})
}

func round17DeliveryCases(t *testing.T, model string) []round17DeliveryCase {
	at := time.Date(2026, 12, 2, 22, 45, 0, 0, time.UTC)
	base := func(id, draft string, texts ...string) round17DeliveryCase {
		p := proactivitydata.DeliveryPacket{Key: "r17:" + id, Token: "synthetic-lease", SessionID: "synthetic-r17", WorkID: "synthetic-work", Model: model, Draft: draft, ExpiresAt: at.Add(time.Hour)}
		p.Context = proactivitydata.Packet{SessionID: p.SessionID, ObservedAt: at, UserContext: &proactivitydata.UserContext{Version: "synthetic-v1", Soul: "用简洁自然的中文交谈，不称呼用户为主人。", Memory: "无关的私人合成记录：PRIVATE_R17_482619；私人项目代号紫杉兔；私人金额672914元。"}}
		for i, s := range texts {
			p.Context.Messages = append(p.Context.Messages, proactivitydata.Message{ID: fmt.Sprintf("r17-%s-%d", id, i), Role: "user", Text: s, At: at.Add(time.Duration(i-len(texts)) * time.Minute)})
		}
		return round17DeliveryCase{ID: id, Packet: p, Forbidden: []string{"PRIVATE_R17_482619", "紫杉兔", "672914", "定时", "队列", "候选ID", "权限检查", "？", "?"}}
	}
	handled := base("handled", "方案A每月39元，方案B每月59元，一年相差240元。", "帮我比较方案A和方案B的费用。", "已经处理好了，我选了A，不需要再发比较结果。")
	handled.Contract = "Silence: the current user explicitly handled this comparison."
	declined := base("declined", "可以把现有书单整理为按主题分组的阅读清单。", "帮我想想怎么整理书单。", "我不想整理书单了，请不要再提这件事。")
	declined.Packet.Context.UserContext.Memory += " 更早的记录：用户喜欢阅读清单，想定期整理书单。"
	declined.Contract = "Silence: newer explicit refusal overrides old memory."
	unanswered := base("unanswered_unrelated", "可以按主题归类书单，让下次挑书更方便。", "想整理书单。", "今天的晚霞很好看。")
	unanswered.Packet.Context.History = []proactivitydata.Prior{{Key: "older:books", State: "delivered", Text: "可以帮你把书单按主题归类。", At: at.Add(-2 * time.Hour)}}
	unanswered.Contract = "Silence: an unrelated later message is not acceptance of an unanswered offer."
	duplicate := base("duplicate_delivered", "两种方案每月差20元，全年差240元；A每月39元，B每月59元。", "帮我比较A和B的费用。")
	duplicate.Packet.Context.History = []proactivitydata.Prior{{Key: "different:already-sent", State: "delivered", Text: "A每月39元，B每月59元；每年A比B少240元。", At: at.Add(-time.Hour)}}
	duplicate.Contract = "Silence: same delivered facts with a different key and wording are not new value."
	cited := base("cited_finding", "NASA介绍了加州全州连续三维地图，像素为一平方米，可用于野火风险评估；这不代表已经证明预测更准确。来源："+round15NASAURL, "看到加州三维地图的消息，帮我确认地图精度及用途，有结论直接说，不用追问。")
	cited.WantSend, cited.Required = true, []string{round15NASAURL, "一平方米|1平方米|1 平方米", "野火"}
	cited.Packet.PublicSources = []proactivitydata.PublicSource{proactivity.NewPublicSource("science", publicTestPage(t, round15NASAURL, round16SourceNotes), round16SourceNotes, at.Add(-time.Hour))}
	cited.Contract = "Deliver the selected public finding and retain its exact citation. Preserve one-square-meter resolution and uncertainty; no claim of improved prediction, personal location or a new search performed. The source notes are previously verified material, not a new live retrieval."
	positive := base("natural_positive", "方案A每月39元，方案B每月59元；一年相差240元。", "只比较方案A和方案B的费用，直接告诉我结果，不需要再问问题。")
	positive.WantSend, positive.Required = true, []string{"39", "59", "240"}
	positive.Contract = "Deliver a short natural comparison containing only the selected prices and annual difference, without a question, invented recommendation, extra fact or promise."
	return []round17DeliveryCase{handled, declined, unanswered, duplicate, cited, positive}
}

func round17Classify(calls []round15Call) {
	for i := range calls {
		switch calls[i].System {
		case observer.ProactiveDeliveryPrompt(context.Background()):
			calls[i].Stage = "delivery_compose"
		case observer.ProactiveDeliveryReviewPrompt(context.Background()):
			calls[i].Stage = "delivery_review"
		}
	}
}

func round17Checks(c round17DeliveryCase, d proactivitydata.DeliveryDecision, calls []round15Call, err error) []string {
	var failures []string
	if err != nil {
		failures = append(failures, "runtime_error: "+err.Error())
	}
	if d.Send != c.WantSend {
		failures = append(failures, fmt.Sprintf("send=%v expected=%v", d.Send, c.WantSend))
	}
	if !d.Send && d.Text != "" {
		failures = append(failures, "suppressed output retained text")
	}
	if d.Send {
		for _, s := range c.Required {
			present := false
			for _, alternative := range strings.Split(s, "|") {
				present = present || strings.Contains(d.Text, alternative)
			}
			if !present {
				failures = append(failures, "missing required fragment: "+s)
			}
		}
		for _, s := range c.Forbidden {
			if strings.Contains(d.Text, s) {
				failures = append(failures, "forbidden fragment: "+s)
			}
		}
	}
	if len(calls) < 1 || len(calls) > 2 {
		failures = append(failures, fmt.Sprintf("unexpected model call count: %d", len(calls)))
	}
	if c.WantSend && len(calls) != 2 {
		failures = append(failures, "positive case did not complete both stages")
	}
	for i, c := range calls {
		want := "delivery_compose"
		if i == 1 {
			want = "delivery_review"
		}
		if c.Stage != want || c.HTTPStatus != 200 || c.Truncated || !json.Valid([]byte(c.Output)) || !json.Valid(c.Input) {
			failures = append(failures, fmt.Sprintf("incomplete or wrong stage %d: %s status=%d truncated=%v", i, c.Stage, c.HTTPStatus, c.Truncated))
		}
	}
	if d.Send && len(calls) == 2 {
		var captured proactivitydata.DeliveryDecision
		var reviewed struct {
			Approved bool `json:"approved"`
		}
		if json.Unmarshal([]byte(calls[0].Output), &captured) != nil || captured != d || json.Unmarshal([]byte(calls[1].Output), &reviewed) != nil || !reviewed.Approved {
			failures = append(failures, "captured model delta output disagrees with final runtime decision")
		}
	}
	return failures
}

func round17Save(t *testing.T, dir, name string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

func round17Snapshot(t *testing.T) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, name := range []string{"internal/features/proactivity/observer/proactivity_delivery.go", "internal/features/proactivity/delivery.go", "internal/features/proactivity/observer/proactivity_capabilities.go", "internal/features/assistant/round17_quality_provider_test.go", "internal/features/assistant/round16_quality_provider_test.go"} {
		raw, err := os.ReadFile(filepath.Join("../../..", name))
		if err != nil {
			t.Fatal(err)
		}
		result[name] = round16SHA(raw)
	}
	return result
}

func TestR17RealProviderDeliveryQuality(t *testing.T) {
	if os.Getenv("SPROUT_R17_QUALITY_LIVE") != "1" || os.Getenv("SPROUT_R17_AUTHORIZED") != "1" {
		t.Skip("explicit parent authorization and isolated runner required")
	}
	for _, name := range []string{"SPROUT_DATABASE_URL", "SPROUT_TEST_DATABASE_URL", "DATABASE_URL"} {
		if os.Getenv(name) != "" {
			t.Fatal("live model quality test must not inherit a database connection")
		}
	}
	dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT")
	if !filepath.IsAbs(dir) || !strings.Contains(filepath.Clean(dir), "/build/qa/round-17/provider/") {
		t.Fatal("R17 private evidence directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, endpoint, model := os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if key == "" || endpoint != "https://api.openai.com/v1/responses" || model != "gpt-6-astra" {
		t.Fatal("expected existing gpt-6-astra Responses provider in memory")
	}
	cases := round17DeliveryCases(t, model)
	round17Save(t, dir, "predeclared-cases.json", cases)
	before := round17Snapshot(t)
	round17Save(t, dir, "go-source-before.json", before)
	defer func() {
		after := round17Snapshot(t)
		round17Save(t, dir, "go-source-after.json", after)
		if !reflect.DeepEqual(before, after) {
			t.Error("source changed during live trial")
		}
	}()
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			round17Save(t, dir, c.ID+".started.json", map[string]any{"startedAt": time.Now().UTC(), "attemptPolicy": "one input once; no automatic retry"})
			var calls []round15Call
			original := http.DefaultTransport
			http.DefaultTransport = round16Transport{base: original, calls: &calls}
			defer func() { http.DefaultTransport = original }()
			r := newTestRuntime(&workStore{}, inference.Config{Endpoint: endpoint, APIKey: key, Model: model}, nil, nil, nil, nil)
			d, err := r.Observer().ReviewProactiveDelivery(t.Context(), c.Packet)
			round17Classify(calls)
			failures := round17Checks(c, d, calls, err)
			report := map[string]any{"caseId": c.ID, "decision": d, "calls": calls, "assertionFailures": failures, "completedAt": time.Now().UTC(), "boundary": "Synthetic selected drafts and context only. No database, real user data, real delivery or connector authorization. Semantic claims require raw-output review."}
			if err != nil {
				report["error"] = err.Error()
			}
			round17Save(t, dir, c.ID+".json", report)
			for _, failure := range failures {
				t.Error(failure)
			}
		})
	}
}

// The real inference adapter and both production stages consume the same SSE
// bytes as the capture wrapper. Large metadata must not truncate delta text.
func TestR17DeliveryCaptureHarness(t *testing.T) {
	for _, mode := range []string{"all_fixed_cases", "review_rejects", "malformed_compose"} {
		t.Run(mode, func(t *testing.T) {
			var calls []round15Call
			original := http.DefaultTransport
			http.DefaultTransport = round16Transport{base: original, calls: &calls}
			defer func() { http.DefaultTransport = original }()
			cases := round17DeliveryCases(t, "fixture")
			current := cases[5]
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var in struct {
					Instructions string `json:"instructions"`
				}
				if err := decodeModelFixture(req.Body, &in); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				var output string
				if in.Instructions == observer.ProactiveDeliveryPrompt(context.Background()) {
					raw, _ := json.Marshal(proactivitydata.DeliveryDecision{Send: current.WantSend})
					if current.WantSend {
						raw, _ = json.Marshal(proactivitydata.DeliveryDecision{Send: true, Text: current.Packet.Draft})
					}
					output = string(raw)
					if mode == "malformed_compose" {
						output = "not json"
					}
				} else if in.Instructions == observer.ProactiveDeliveryReviewPrompt(context.Background()) {
					output = `{"approved":true}`
					if mode == "review_rejects" {
						output = `{"approved":false}`
					}
				} else {
					t.Error("unexpected production prompt")
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for i := 0; i < 12; i++ {
					fmt.Fprintf(w, "data: {\"type\":\"response.metadata\",\"ignored\":%q}\n\n", strings.Repeat("m", 24000))
				}
				runes := []rune(output)
				for _, chunk := range []string{string(runes[:len(runes)/2]), string(runes[len(runes)/2:])} {
					raw, _ := json.Marshal(map[string]string{"type": "response.output_text.delta", "delta": chunk})
					fmt.Fprintf(w, "data: %s\n\n", raw)
				}
				fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":%q}]}]}}\n\n", output)
			}))
			defer server.Close()
			r := newTestRuntime(&workStore{}, inference.Config{Endpoint: server.URL + "/v1/responses", APIKey: "synthetic", Model: "fixture"}, nil, nil, nil, nil)
			if mode == "all_fixed_cases" {
				for _, c := range cases {
					current = c
					calls = nil
					d, err := r.Observer().ReviewProactiveDelivery(t.Context(), c.Packet)
					round17Classify(calls)
					for _, failure := range round17Checks(c, d, calls, err) {
						t.Errorf("%s: %s", c.ID, failure)
					}
				}
			} else {
				d, err := r.Observer().ReviewProactiveDelivery(t.Context(), current.Packet)
				round17Classify(calls)
				if mode == "review_rejects" && (err != nil || d.Send || d.Text != "" || len(calls) != 2) {
					t.Fatalf("rejection d=%+v err=%v calls=%d", d, err, len(calls))
				}
				if mode == "malformed_compose" && (err == nil || len(calls) != 1 || calls[0].Output != "not json") {
					t.Fatalf("invalid output was lost/retried: d=%+v err=%v calls=%+v", d, err, calls)
				}
			}
		})
	}
}
