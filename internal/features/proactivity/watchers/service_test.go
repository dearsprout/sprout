package watchers

import (
	"testing"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestWatcherJSON(t *testing.T) {
	for _, raw := range []string{`{}`, `[]`, `null`, `{"status":"wake"}`, `{"status":"wake","summary":" "}`, `{"status":"silent","data":1}`, `{"status":"silent","status":"silent"}`, `{"status":"silent"} {}`, `{"status":"silent"}x`, `{"status":"other"}`, "\xff"} {
		if _, err := decode([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{`{"status":"silent"}`, `{"status":"wake","summary":"changed","data":[1,2]}`} {
		if _, err := decode([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWatcherConcurrency(t *testing.T) {
	s := new(Service)
	w := data.Watcher{ID: "one", SessionID: "a"}
	first, release, ok := s.acquire(t.Context(), w)
	if !ok {
		t.Fatal("first slot")
	}
	if _, _, ok := s.acquire(t.Context(), w); ok {
		t.Fatal("overlap")
	}
	w.ID = "two"
	second, free, ok := s.acquire(t.Context(), w)
	if !ok {
		t.Fatal("second slot")
	}
	defer free()
	w.ID = "three"
	if _, _, ok := s.acquire(t.Context(), w); ok {
		t.Fatal("third slot")
	}
	s.Stop("a", "one")
	if first.Err() == nil || second.Err() != nil {
		t.Fatal("wrong cancellation scope")
	}
	release()
	third, finish, ok := s.acquire(t.Context(), w)
	if !ok {
		t.Fatal("slot not released")
	}
	defer finish()
	s.Stop("", "")
	if third.Err() == nil || second.Err() == nil {
		t.Fatal("not cancelled")
	}
}
