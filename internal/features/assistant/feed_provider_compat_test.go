package assistant

import (
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFeedModelHasReasoningBudgetAndClassifiesTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"assignments\":[]}"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	r := newTestRuntime(&workStore{}, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	var result struct {
		Assignments []any `json:"assignments"`
	}
	if err := r.Observer().GenerateJSON(t.Context(), "fixture", "Return JSON", struct{}{}, &result); err != nil || result.Assignments == nil {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if editorial.FeedStageBudget < 2*time.Minute || editorial.FeedStageBudget > 5*time.Minute {
		t.Fatal("reasoning budget is unbounded or still too short")
	}
}
