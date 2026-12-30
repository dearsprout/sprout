package assistant

import (
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"fmt"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type scheduledResearchFixture struct {
	workStore
}

func (s *scheduledResearchFixture) FinishResearch(_ context.Context, _ workdata.Work, result, reason string) error {
	s.result, s.failure = result, reason
	return nil
}

func TestScheduledPublicResearchSeparatesExecutionAndResolution(t *testing.T) {
	const source = "https://example.com/fixture"
	const evidence = "INTERNAL PUBLIC EVIDENCE"
	const notification = "The page changed."
	var rounds atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := decodeModelFixture(r.Body, &request); err != nil || len(request.Messages) == 0 {
			t.Error("invalid model request", err)
			http.Error(w, "fixture", http.StatusBadRequest)
			return
		}
		next := rounds.Add(1)
		last := request.Messages[len(request.Messages)-1]
		w.Header().Set("Content-Type", "application/json")
		if next < 3 && (len(request.Tools) != 4 || request.Tools[0].Function.Name != "browser.find" || request.Tools[1].Function.Name != "browser.lookup_citation_url" || request.Tools[2].Function.Name != "browser.open" || request.Tools[3].Function.Name != "browser.search") {
			t.Errorf("execution saw unexpected tools: %+v", request.Tools)
		}
		var output string
		switch next {
		case 1:
			if last.Role != "user" || !strings.Contains(last.Content, source) {
				t.Errorf("execution received incorrect brief: %+v", last)
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"read","type":"function","function":{"name":"browser.open","arguments":"{\"url_id\":\"https://example.com/fixture\"}"}}]}}]}`)
			return
		case 2:
			if last.Role != "tool" || !strings.Contains(last.Content, evidence) {
				t.Errorf("execution did not read evidence: %+v", last)
			}
			output = evidence + " " + source
		case 3:
			raw, _ := json.Marshal(request.Messages)
			if len(request.Tools) != 0 || !strings.Contains(string(raw), evidence) {
				t.Errorf("resolver had tools or lacked the saved report: %+v", request)
			}
			output = `{"deliver":true,"text":"` + notification + `","reason":"confirmed new evidence"}`
		default:
			t.Errorf("unexpected extra model round %d", next)
		}
		encoded, _ := json.Marshal(output)
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}]}`, encoded)
	}))
	defer provider.Close()
	store := &scheduledResearchFixture{}
	runtime := newScheduledTestRuntime(store, inference.Config{Endpoint: provider.URL, Model: "fake"},
		toolspkg.WithPublicReader(func(_ context.Context, address string) (publicwebcontract.Page, error) {
			if address != source {
				t.Errorf("public reader used %q", address)
			}
			return publicwebcontract.Page{
				Status: "success", URL: source, Title: evidence, Complete: true,
				Paragraphs: []publicwebcontract.Paragraph{{Index: 1, Text: evidence}},
			}, nil
		}))
	work := workdata.Work{Submission: workdata.Submission{
		ID: "research-work", SessionID: "session", Kind: "research", Text: "Check " + source,
		Scheduled: true, ScheduledPublicResearch: true,
	}}
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if rounds.Load() != 3 || store.result != notification || len(store.events) != 0 ||
		!strings.Contains(store.last.Messages[len(store.last.Messages)-2].Text(), evidence) {
		t.Fatalf("rounds=%d result=%q events=%+v checkpoint=%+v", rounds.Load(), store.result, store.events, store.last)
	}
}

func TestScheduledPublicResearchRejectsAnUnreadSource(t *testing.T) {
	var rounds atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if rounds.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"read","type":"function","function":{"name":"browser.open","arguments":"{\"url_id\":\"https://example.com/fixture\"}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"A fabricated public report."}}]}`)
	}))
	defer provider.Close()
	store := &scheduledResearchFixture{}
	runtime := newScheduledTestRuntime(store, inference.Config{Endpoint: provider.URL, Model: "fake"},
		toolspkg.WithPublicReader(func(_ context.Context, address string) (publicwebcontract.Page, error) {
			return publicwebcontract.Page{Status: "blocked", URL: address}, nil
		}))
	work := workdata.Work{Submission: workdata.Submission{
		ID: "research-work", SessionID: "session", Kind: "research", Text: "Check https://example.com/fixture",
		Scheduled: true, ScheduledPublicResearch: true,
	}}
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if rounds.Load() != 2 || store.result != "" || !strings.Contains(store.failure, "did not obtain") ||
		store.last.Report != "" {
		t.Fatalf("unsupported report reached resolution: rounds=%d result=%q failure=%q", rounds.Load(), store.result, store.failure)
	}
}

func newScheduledTestRuntime(store *scheduledResearchFixture, config inference.Config, opts ...toolspkg.Option) *Runtime {
	search := webcap.SearchFunc(func(context.Context, webcap.Query) (webcap.Response, error) {
		return webcap.Response{Provider: "fixture", Results: []webcap.Result{}}, nil
	})
	r := fixtureRuntime(store, inference.New(config), nil, nil, toolspkg.New(store, nil, search, nil, nil, nil, opts...), testAuthorizer(store))
	r.SetSearcher(search)
	return r
}

func TestScheduledResearchWithoutSourcesCanReadSuppliedURL(t *testing.T) {
	store := &scheduledResearchFixture{}
	const address = "https://example.org/notice"
	model := replies(llm.Assistant("", llm.ToolCall{ID: "read", Name: "browser.open", Arguments: `{"url_id":"https://example.org/notice"}`}), llm.Assistant("evidence "+address), llm.Assistant(`{"deliver":true,"reason":"verified","text":"done"}`))
	r := fixtureRuntime(store, model, nil, nil, toolspkg.New(store, nil, nil, nil, nil, nil, toolspkg.WithPublicReader(func(_ context.Context, u string) (publicwebcontract.Page, error) {
		if u != address {
			t.Fatal(u)
		}
		return publicwebcontract.Page{URL: u, Status: "success", Complete: true, Paragraphs: []publicwebcontract.Paragraph{{Index: 1, Text: "evidence"}}}, nil
	})), testAuthorizer(store))
	w := traceWork("research")
	w.Scheduled = true
	w.ScheduledPublicResearch = true
	w.Text = "Check " + address
	traceExecute(t, r, w, model, 3)
	if len(model.Requests[0].Tools) != 3 || store.result != "done" {
		t.Fatal(store.failure, store.result)
	}
}
