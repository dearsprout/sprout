package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"testing"
)

type feedAgentModel struct {
	complete func(context.Context, llm.Request) (runagent.Item, error)
}

func (m feedAgentModel) Complete(ctx context.Context, r llm.Request, _ llm.StreamSink) (llm.Response, error) {
	v, err := m.complete(ctx, r)
	return llm.Response{Message: v.Message}, err
}
func TestAgentJournalFailureFencesOtherChildren(t *testing.T) {
	commits := 0
	failure := errors.New("ambiguous storage failure")
	repo := &fixtureFeedRecords{persist: func(map[string]json.RawMessage) error { commits++; return failure }}
	j := editorial.NewRecords(repo, workdata.Work{})
	if err := j.Save(t.Context(), "reporter-a", json.RawMessage(`{}`)); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if err := j.Save(t.Context(), "reporter-b", json.RawMessage(`{}`)); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if commits != 1 || repo.records["/reporter-b"] != nil {
		t.Fatal("another child overwrote uncertain committed state")
	}
}
