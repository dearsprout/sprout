package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

type snapshotStore struct {
	Store
	snapshots map[string]json.RawMessage
	fail      error
}

func (s *snapshotStore) WorkPrompts(_ context.Context, sessionID, workID string) (json.RawMessage, error) {
	return s.snapshots[sessionID+workID], s.fail
}
func (s *snapshotStore) PinWorkPrompts(_ context.Context, w workdata.Work, raw json.RawMessage) (json.RawMessage, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	key := w.SessionID + w.ID
	if s.snapshots[key] == nil {
		s.snapshots[key] = append(json.RawMessage(nil), raw...)
	}
	return s.snapshots[key], nil
}

func TestWorkPromptVersionPinnedBeforeDispatch(t *testing.T) {
	dir := t.TempDir()
	id := "session/title"
	if err := prompt.Export(dir, id); err != nil {
		t.Fatal(err)
	}
	publish := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, id+".md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := prompt.Apply(dir); err != nil {
			t.Fatal(err)
		}
	}
	publish("version one")
	catalog, err := prompt.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &snapshotStore{snapshots: map[string]json.RawMessage{}}
	r := &Runtime{store: store, prompts: catalog}
	observed := []string{}
	r.handlers = job.NewRouter(func(w workdata.Work) string { return w.Kind }, func(ctx context.Context, w workdata.Work) error {
		observed = append(observed, promptdata.Resolve(ctx, id))
		return nil
	})
	first := workdata.Work{Submission: workdata.Submission{ID: "one", SessionID: "A", Kind: "chat"}}
	if err = r.execute(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	publish("version two")
	if err = r.execute(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if err = r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "two", SessionID: "A", Kind: "chat"}}); err != nil {
		t.Fatal(err)
	}
	if err = r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "legacy", SessionID: "A", Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(json.RawMessage(`{"version":1}`))}}); err == nil {
		t.Fatal(err)
	}
	if len(observed) != 3 || observed[0] != "version one" || observed[1] != "version one" || observed[2] != "version two" {
		t.Fatalf("versions=%v", observed)
	}
	// A running handler retains its context even after the next bundle activates.
	ctx, err := r.workPromptContext(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if promptdata.Resolve(ctx, id) != "version one" {
		t.Fatal("live context drifted")
	}
	if err = r.execute(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	store.fail = errors.New("snapshot unavailable")
	if err = r.execute(t.Context(), first); err == nil || len(observed) != 4 {
		t.Fatal("model dispatch ignored snapshot failure")
	}
}

type failedSnapshotStore struct {
	snapshotStore
	failures []string
}

func (s *failedSnapshotStore) Finish(_ context.Context, _ workdata.Work, result, failure string) error {
	s.failures = append(s.failures, failure)
	return nil
}
func TestFeedUnusablePinnedSnapshotSettlesAfterFailureLimit(t *testing.T) {
	store := &failedSnapshotStore{snapshotStore: snapshotStore{snapshots: map[string]json.RawMessage{"sjob": json.RawMessage(`{"version":1}`)}}}
	r := &Runtime{store: store}
	w := workdata.Work{Submission: workdata.Submission{SessionID: "s", ID: "job", Kind: "feed"}}
	if err := r.execute(t.Context(), w); err == nil || len(store.failures) != 0 {
		t.Fatal(err, store.failures)
	}
	w.Failures = maxWorkFailures
	store.fail = errors.New("temporary database error")
	if err := r.execute(t.Context(), w); !errors.Is(err, store.fail) || len(store.failures) != 0 {
		t.Fatal(err, store.failures)
	}
	store.fail = nil
	if err := r.execute(t.Context(), w); err != nil || len(store.failures) != 1 || store.failures[0] != "saved work has no valid prompt snapshot" {
		t.Fatal(err, store.failures)
	}
}
