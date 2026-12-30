package tavily

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
)

type quotaStore struct {
	state web.State
	cache map[string][]web.Result
}

func TestNewsParamsScopeAndBounds(t *testing.T) {
	n := 3
	d := web.SourceDef{ID: "test", Engine: "tavily", Secret: "fixture", Timeout: time.Second, Weight: 1, Verticals: []string{"news"}, Params: web.Params{NewsTimeRange: "week", NewsMinResults: &n}}
	copy := d.Clone()
	for _, n = range []int{-1, 11} {
		if d.Validate() == nil || copy.Validate() != nil || *copy.Params.NewsMinResults != 3 {
			t.Fatal("invalid threshold accepted or clone mutated")
		}
	}
	d = copy
	d.Params.NewsTimeRange = "decade"
	if d.Validate() == nil {
		t.Fatal("invalid window accepted")
	}
	d.Params.NewsTimeRange, d.Engine, d.Secret = "week", "hn", ""
	if d.Validate() == nil {
		t.Fatal("news params leaked to a different engine")
	}
}

func (m *quotaStore) UpdateState(_ context.Context, key string, f func(*web.State)) error {
	if key != "@tavily/test" {
		return fmt.Errorf("wrong quota bucket %q", key)
	}
	f(&m.state)
	return nil
}
func (m *quotaStore) Cached(_ context.Context, key string, _ time.Time) ([]web.Result, bool, error) {
	hits, ok := m.cache[key]
	return hits, ok, nil
}
func (m *quotaStore) Cache(_ context.Context, key string, hits []web.Result, _ time.Time) error {
	m.cache[key] = hits
	return nil
}

func TestPreferredNewsRequests(t *testing.T) {
	disabled, minimum := 0, 2
	for _, tc := range []struct {
		name       string
		window     string
		threshold  *int
		quota      int
		vertical   string
		wantStatus string
	}{
		{"default week", "", nil, 2, "", "completed"},
		{"quota exhausted", "month", nil, 1, "", "skipped"},
		{"threshold met", "day", &minimum, 2, "", ""},
		{"fallback disabled", "week", &disabled, 2, "", ""},
		{"explicit news", "year", nil, 2, "news", ""},
		{"general failed", "week", nil, 2, "", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var params map[string]any
				if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
					t.Error(err)
					return
				}
				if requests.Add(1) == 1 {
					window := tc.window
					if window == "" {
						window = "week"
					}
					if params["topic"] != "news" || params["time_range"] != window || params["include_published_date"] != true {
						t.Error(params)
					}
					fmt.Fprint(w, `{"results":[{"url":"https://one.example/post"},{"url":"https://one.example/post#dup"},{"url":"https://two.example/news"}]}`)
					return
				}
				if params["topic"] != "general" || params["time_range"] != nil {
					t.Error(params)
				}
				if tc.wantStatus == "failed" {
					fmt.Fprint(w, `{"error":"unavailable"}`)
					return
				}
				fmt.Fprint(w, `{"results":[{"url":"https://one.example/post"},{"url":"https://three.example/post"}]}`)
			}))
			defer srv.Close()
			d := web.SourceDef{ID: "preferred", Engine: "tavily", Secret: "test", Timeout: time.Second, Weight: 1, Verticals: []string{"general", "news"}, Params: web.Params{Topic: "general", NewsTimeRange: tc.window, NewsMinResults: tc.threshold}}
			d.Quota.Monthly = tc.quota
			if err := d.Validate(); err != nil {
				t.Fatal(err)
			}
			engine := New(d, "fixture", func(ctx context.Context, in web.Request) ([]byte, error) {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, bytes.NewReader(in.Body))
				if err != nil {
					return nil, err
				}
				resp, err := srv.Client().Do(req)
				if err != nil {
					return nil, err
				}
				defer resp.Body.Close()
				return io.ReadAll(resp.Body)
			})
			store := &quotaStore{cache: map[string][]web.Result{}}
			svc := web.Service{Sources: []web.Source{{Def: d, Engine: engine}}, Store: store}
			q := web.Query{Query: "quantum error correction", PreferNews: tc.vertical == "", Limit: 5}
			if tc.vertical != "" {
				q.Verticals = []string{tc.vertical}
			}
			res, err := svc.Search(t.Context(), q)
			wantRequests, wantResults := 1, 2
			if tc.vertical != "" {
				wantResults = 0
			}
			if tc.wantStatus == "completed" || tc.wantStatus == "failed" {
				wantRequests++
			}
			if tc.wantStatus == "completed" {
				wantResults++
			}
			if err != nil || len(res.Results) != wantResults || int(requests.Load()) != wantRequests || store.state.Used != wantRequests {
				t.Fatal(res, err, requests.Load(), store.state)
			}
			if tc.wantStatus == "" {
				if len(res.Fallbacks) != 0 {
					t.Fatal(res.Fallbacks)
				}
				return
			}
			if len(res.Fallbacks) != 1 || res.Fallbacks[0].NewsResults != 2 || res.Fallbacks[0].Status != tc.wantStatus || res.Fallbacks[0].QuotaUsed != wantRequests-1 {
				t.Fatal(res.Fallbacks)
			}
			if tc.wantStatus == "completed" {
				cached, err := svc.Search(t.Context(), q)
				if err != nil || len(cached.Results) != 3 || len(cached.Fallbacks) != 1 || cached.Fallbacks[0].Status != "cached" || cached.Fallbacks[0].QuotaUsed != 0 || requests.Load() != 2 {
					t.Fatal(cached, err)
				}
			}
		})
	}
}

func TestDeclaredSearchDates(t *testing.T) {
	for _, days := range []int{3, 14, 90, 180} {
		now := time.Now().UTC()
		engine := New(web.SourceDef{}, "fixture", func(ctx context.Context, r web.Request) ([]byte, error) {
			var params map[string]any
			if err := json.Unmarshal(r.Body, &params); err != nil || params["start_date"] != now.AddDate(0, 0, -days).Format(time.DateOnly) || params["time_range"] != nil || params["topic"] != "news" || params["include_published_date"] != true {
				t.Fatal(params, err)
			}
			return []byte(`{"results":[]}`), nil
		})
		if _, err := engine.Search(t.Context(), web.Query{TimeSensitivity: fmt.Sprintf("recent_%dd", days), Verticals: []string{"finance"}}); err != nil {
			t.Fatal(err)
		}
	}
}
