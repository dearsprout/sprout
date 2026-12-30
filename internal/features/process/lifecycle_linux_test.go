package process

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"encoding/json"
	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type lifecycleStore struct {
	fixtureStore
	revoked, confirmed, settled bool
	started                     chan struct{}
}

func (s *lifecycleStore) StartProcess(ctx context.Context, _ workdata.Work, _ hostport.Owner, _ rttool.Call, start func(context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked {
		return recorderr.ErrConflict
	}
	err := start(ctx)
	close(s.started)
	return err
}
func (s *lifecycleStore) ProcessStops(context.Context) ([]processdata.Stop, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked && !s.confirmed {
		return []processdata.Stop{{Owner: s.owner, AwaitingResult: !s.settled}}, nil
	}
	return nil, nil
}
func (s *lifecycleStore) ConfirmProcessStop(context.Context, hostport.Owner) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.confirmed = true
	return nil
}
func (s *lifecycleStore) CommitProcessReply(_ context.Context, c hostport.Completion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = c.Result.Status != "running"
	if c.Result.Status != "running" {
		s.inline++
	}
	return nil
}
func (s *lifecycleStore) ReceiveProcessCompletion(context.Context, hostport.Completion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = true
	s.delivered++
	return nil
}

func TestLinuxCoordinatorStopsOwnedTreeOutsideStartFence(t *testing.T) {
	bwrap := os.Getenv("SPROUT_TEST_BWRAP")
	if bwrap == "" {
		t.Skip("set SPROUT_TEST_BWRAP on a confined Linux test host")
	}
	for _, background := range []bool{false, true} {
		t.Run(map[bool]string{false: "foreground", true: "background"}[background], func(t *testing.T) {
			dir := t.TempDir()
			workspace := filepath.Join(dir, "workspace")
			host, err := hostexec.Open(t.Context(), hostexec.Config{AssistantHome: workspace, StateDir: filepath.Join(dir, "private"), Bwrap: bwrap, CgroupRoot: os.Getenv("SPROUT_TEST_CGROUP")})
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			owner := hostport.Owner{SessionID: "conversation", AgentID: "agent", ActionID: "action"}
			store := &lifecycleStore{fixtureStore: fixtureStore{owner: owner}, started: make(chan struct{})}
			c, err := Open(t.Context(), host, store)
			if err != nil {
				t.Fatal(err)
			}
			request := hostport.Request{Command: `setsid /bin/sh -c 'while :; do printf x >> child-live; sleep 0.02; done' & wait`, Background: background}
			raw, _ := json.Marshal(request)
			done := make(chan error, 1)
			go func() {
				_, err := c.Exec(t.Context(), workdata.Work{}, rttool.Call{ToolCall: llm.ToolCall{Arguments: string(raw)}})
				done <- err
			}()
			select {
			case <-store.started:
			case <-time.After(3 * time.Second):
				t.Fatal("did not launch")
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				b, _ := os.ReadFile(filepath.Join(workspace, "child-live"))
				if len(b) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("detached child never ran")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if background {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					t.Fatal("background window did not return")
				}
			}
			// Revoke can acquire the admission lock while foreground Await is pending.
			revoked := make(chan struct{})
			go func() { store.mu.Lock(); store.revoked = true; store.mu.Unlock(); close(revoked) }()
			select {
			case <-revoked:
			case <-time.After(time.Second):
				t.Fatal("foreground wait holds start fence")
			}
			other := hostport.Owner{SessionID: "conversation", AgentID: "other-agent", ActionID: "other"}
			r, err := host.Exec(t.Context(), other, hostport.Request{Command: "sleep 30", Background: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := c.StopRevoked(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !background {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("foreground call stuck after kill")
				}
			}
			if err := c.StopRevoked(t.Context()); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(filepath.Join(workspace, "child-live"))
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(120 * time.Millisecond)
			after, _ := os.ReadFile(filepath.Join(workspace, "child-live"))
			if len(before) != len(after) {
				t.Fatal("detached child survived stop")
			}
			still, err := host.Outcome(other)
			if err != nil || still.Status != "running" {
				t.Fatal("stopped another agent", r.SessionID, err)
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			if !store.confirmed || !store.settled {
				t.Fatal("stop receipt incomplete")
			}
			if background && (store.delivered != 1 || store.inline != 0) {
				t.Fatalf("background duplicated: %d %d", store.delivered, store.inline)
			}
			if !background && (store.inline != 1 || store.delivered != 0) {
				t.Fatalf("foreground duplicated: %d %d", store.inline, store.delivered)
			}
		})
	}
}
