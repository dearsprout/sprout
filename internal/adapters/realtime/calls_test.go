package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCallSelectionPreservesConcurrentEarlyEnd(t *testing.T) {
	provider, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws://127.0.0.1:1", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	selecting, release := make(chan struct{}), make(chan struct{})
	manager := NewManager(t.Context(), provider, nil, func(ctx context.Context) (*RealtimeProvider, error) {
		close(selecting)
		select {
		case <-release:
			return provider, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	type outcome struct {
		start   contract.StartResult
		created bool
		err     error
	}
	result := make(chan outcome, 1)
	go func() {
		start, created, err := manager.Start(ctx, "source", contract.StartRequest{ID: "call"})
		result <- outcome{start, created, err}
	}()
	select {
	case <-selecting:
	case <-ctx.Done():
		t.Fatal("call did not begin selecting its provider")
	}
	ended, err := manager.EndBeforeStart("source", "call")
	close(release)
	if err != nil || ctx.Err() != nil || ended.Reason != "ended_before_start" {
		t.Fatalf("hangup did not settle during model lookup: %+v, %v", ended, err)
	}
	select {
	case got := <-result:
		if got.err != nil || got.created || got.start.MediaToken != "" || got.start.Call != ended {
			t.Fatalf("call was admitted after early hangup: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("call did not settle after model lookup")
	}
}

func TestCallTokenExpiresAndCannotCrossSession(t *testing.T) {
	provider, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws://127.0.0.1:1", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(t.Context(), provider, nil, nil)
	first, created, err := manager.Start(t.Context(), "source", contract.StartRequest{ID: "one"})
	if err != nil || !created || first.MediaTokenExpiresAt == nil {
		t.Fatalf("admission failed: %v", err)
	}
	if _, err := manager.ReserveMedia("other", "one", first.MediaToken); !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("unexpected cross-session result: %v", err)
	}
	manager.mu.Lock()
	manager.calls[callKey{"source", "one"}].tokenUntil = time.Now().Add(-time.Second)
	manager.mu.Unlock()
	if _, err := manager.ReserveMedia("source", "one", first.MediaToken); !errors.Is(err, contract.ErrConflict) {
		t.Fatalf("expired media token accepted: %v", err)
	}
	retry, newRun, err := manager.Start(t.Context(), "source", contract.StartRequest{ID: "one"})
	if err != nil || newRun || retry.MediaToken != "" || retry.Call.Reason != "media_token_expired" {
		t.Fatalf("expired admission did not settle: %+v, %v", retry.Call, err)
	}
	if _, created, err := manager.Start(t.Context(), "source", contract.StartRequest{ID: "two"}); err != nil || !created {
		t.Fatalf("new call after expiration failed: %v", err)
	}
}

func TestCallEndBeforeStartIsScopedBoundedAndExpires(t *testing.T) {
	provider, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws://127.0.0.1:1", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(t.Context(), provider, nil, nil)
	ended, err := manager.EndBeforeStart("source", "local")
	if err != nil || ended.Status != contract.Ended || ended.Reason != "ended_before_start" {
		t.Fatalf("early end = %+v, %v", ended, err)
	}
	retry, created, err := manager.Start(t.Context(), "source", contract.StartRequest{ID: "local", Mode: contract.ModeManual})
	if err != nil || created || retry.MediaToken != "" || retry.Call != ended {
		t.Fatalf("late start = %+v, created %t, %v", retry, created, err)
	}
	for i := 1; i < maxEarlyEnds; i++ {
		if _, err := manager.EndBeforeStart("source", fmt.Sprintf("early-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := manager.EndBeforeStart("source", "capacity"); !errors.Is(err, contract.ErrCapacity) {
		t.Fatalf("early-end bound = %v", err)
	}
	other, created, err := manager.Start(t.Context(), "other", contract.StartRequest{ID: "local"})
	if err != nil || !created || other.MediaToken == "" {
		t.Fatalf("early ends affected actual call capacity or another session: %+v, %v", other, err)
	}
	if _, err := manager.ReserveMedia("source", "local", other.MediaToken); !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("cross-session reservation = %v", err)
	}

	manager.mu.Lock()
	key := callKey{"source", "local"}
	expired := manager.earlyEnds[key]
	expired.UpdatedAt = time.Now().Add(-earlyEndRetention)
	manager.earlyEnds[key] = expired
	manager.mu.Unlock()
	start, created, err := manager.Start(t.Context(), "source", contract.StartRequest{ID: "local"})
	if err != nil || !created || start.MediaToken == "" || start.MediaToken == other.MediaToken {
		t.Fatalf("expired early end blocked new call: %+v, %v", start, err)
	}
}

func TestMediaReservationReleasesUntilHandshakeSucceeds(t *testing.T) {
	provider, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws://127.0.0.1:1", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(t.Context(), provider, nil, nil)
	input := contract.StartRequest{ID: "call"}
	first, _, err := manager.Start(t.Context(), "source", input)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := manager.ReserveMedia("source", input.ID, first.MediaToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ReserveMedia("source", input.ID, first.MediaToken); !errors.Is(err, contract.ErrConflict) {
		t.Fatalf("second upgrade while first is pending = %v", err)
	}
	reservation.Release()
	second, err := manager.ReserveMedia("source", input.ID, first.MediaToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reservation.Commit(t.Context()); !errors.Is(err, contract.ErrConflict) {
		t.Fatalf("previous handshake consumed replacement = %v", err)
	}
	media, err := second.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer media.(*Media).manager.releaseMedia()
	retry, _, err := manager.Start(t.Context(), "source", input)
	if err != nil || retry.MediaToken != "" || retry.Call.Status != contract.Connecting {
		t.Fatalf("accepted token was reusable: %+v, %v", retry, err)
	}
	if _, err := manager.End("source", input.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRealtimeProviderRejectsUntrustedConfiguration(t *testing.T) {
	for _, config := range []RealtimeConfig{
		{URL: "ws://provider.example/v1/realtime", Model: "fixture", APIKey: "secret"},
		{URL: "wss://user:secret@provider.example/v1/realtime", Model: "fixture", APIKey: "secret"},
		{URL: "wss://provider.example/v1/realtime", Model: "fixture"},
		{URL: "wss://provider.example/v1/realtime", APIKey: "secret"},
	} {
		provider, err := fixtureNewRealtimeProvider(config)
		if provider != nil || err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid provider admitted or error leaked the configuration")
		}
	}
}

func TestCallKeepsAdmittedProviderModelAndVoice(t *testing.T) {
	ctx := t.Context()
	first, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws://127.0.0.1:1", Model: "first"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws://127.0.0.1:2", Model: "second"})
	if err != nil {
		t.Fatal(err)
	}
	selected, preferred := first, "alloy"
	m := NewRoutedManager(ctx, func() bool { return first != nil }, func(context.Context) (*RealtimeProvider, string, error) { return selected, preferred, nil })
	if _, _, err = m.Start(ctx, "session-a", contract.StartRequest{ID: "call"}); err != nil {
		t.Fatal(err)
	}
	selected, preferred = second, "coral"
	if _, _, err = m.Start(ctx, "session-b", contract.StartRequest{ID: "call"}); err != nil {
		t.Fatal(err)
	}
	old := m.calls[callKey{"session-a", "call"}]
	current := m.calls[callKey{"session-b", "call"}]
	if old.provider != first || old.call.ModelID != "first" || old.preferredVoice != "alloy" ||
		current.provider != second || current.call.ModelID != "second" || current.preferredVoice != "coral" {
		t.Fatal("call routing was not pinned at admission")
	}
}
