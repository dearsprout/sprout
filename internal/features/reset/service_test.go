package reset

import (
	"context"
	"errors"
	contract "github.com/dearsprout/sprout/internal/features/reset/contract"
	"reflect"
	"sync"
	"testing"
)

type fixture struct {
	mu               sync.Mutex
	state            contract.State
	steps            []string
	fail             string
	entered, release chan struct{}
}

func (f *fixture) step(n string) error {
	f.mu.Lock()
	f.steps = append(f.steps, n)
	fail := f.fail == n
	f.mu.Unlock()
	if fail {
		return errors.New(n)
	}
	return nil
}
func (f *fixture) Read(context.Context) (contract.State, error) { return f.state, nil }
func (f *fixture) Write(_ context.Context, s contract.State) error {
	f.state = s
	return f.step(map[bool]string{true: "intent", false: "complete"}[s.Pending])
}
func (f *fixture) Quiesce(context.Context) error {
	if f.entered != nil {
		close(f.entered)
		<-f.release
	}
	return f.step("stop")
}
func (f *fixture) Resume(context.Context) error { return f.step("start") }
func (f *fixture) Erase(context.Context) error  { return f.step("erase") }
func TestResetSerializesAndSurvivesCallerDisconnect(t *testing.T) {
	f := &fixture{entered: make(chan struct{}), release: make(chan struct{})}
	s, err := New(context.Background(), f, f, f)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := s.Reset(ctx); done <- e }()
	<-f.entered
	if _, e := s.Reset(context.Background()); !errors.Is(e, ErrBusy) {
		t.Fatal(e)
	}
	cancel()
	close(f.release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	st, _ := s.Snapshot()
	if st.Pending || st.Epoch != 1 || st.AtMS <= 0 {
		t.Fatal(st)
	}
	if !reflect.DeepEqual(f.steps, []string{"intent", "stop", "erase", "start", "complete"}) {
		t.Fatal(f.steps)
	}
	f.entered = nil
	if _, err = s.Reset(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Snapshot()
	if st.Epoch != 2 {
		t.Fatal(st)
	}
}
func TestResetFailureNeverStartsAndRecoversSameEpoch(t *testing.T) {
	for _, failure := range []string{"stop", "erase", "start"} {
		t.Run(failure, func(t *testing.T) {
			f := &fixture{fail: failure}
			s, _ := New(context.Background(), f, f, f)
			if _, err := s.Reset(context.Background()); err == nil {
				t.Fatal("accepted failed reset")
			}
			if !f.state.Pending || f.state.Epoch != 1 {
				t.Fatal(f.state)
			}
			if failure == "stop" {
				for _, step := range f.steps {
					if step == "erase" {
						t.Fatal("erased before join")
					}
				}
			}
			f.fail = ""
			f.steps = nil
			recovered, _ := New(context.Background(), f, f, f)
			if err := recovered.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			if f.state.Pending || f.state.Epoch != 1 || !reflect.DeepEqual(f.steps, []string{"erase", "complete"}) {
				t.Fatal(f.state, f.steps)
			}
		})
	}
}
