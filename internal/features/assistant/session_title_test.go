package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type titleTestStore struct {
	workStore
	pending bool
	title   string
}

func (s *titleTestStore) SideChatNeedsTitle(context.Context, workdata.Work) (bool, error) {
	return s.pending, nil
}

func (s *titleTestStore) GiveSideChatModelTitle(_ context.Context, _ workdata.Work, title string) error {
	s.title = title
	return nil
}

func TestSideChatTitleUsesSelectedModel(t *testing.T) {
	type request struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	requests := make(chan request, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data request
		if err := decodeModelFixture(r.Body, &data); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- data
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"周五阅读计划"}}]}`))
	}))
	defer endpoint.Close()
	store := &titleTestStore{pending: true}
	r := newTestRuntime(store, inference.Config{Endpoint: endpoint.URL, Model: "default", Models: []string{"preferred"}}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", Model: "preferred", Text: "计划周五阅读"}}
	r.titleSideChat(t.Context(), work)
	if store.title != "周五阅读计划" {
		t.Fatalf("model title was not saved: %q", store.title)
	}
	select {
	case data := <-requests:
		if data.Model != "preferred" || len(data.Messages) != 2 || data.Messages[0].Role != "system" ||
			!strings.Contains(data.Messages[0].Content, "简短纯文本标题") || data.Messages[1].Content != work.Text {
			t.Fatalf("unexpected title request: %+v", data)
		}
	default:
		t.Fatal("title provider was not called")
	}
	store.pending = false
	r.titleSideChat(t.Context(), work)
	select {
	case <-requests:
		t.Fatal("unneeded title request")
	default:
	}
}
