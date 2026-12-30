package modelsettings

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

type pauseStore struct{ p data.Pause }

func (s *pauseStore) ModelPauses(context.Context) ([]data.Pause, error) { return nil, nil }
func (s *pauseStore) SaveModelPause(_ context.Context, p data.Pause, _ string) error {
	s.p = p
	return nil
}

func TestSharedPauseAndProbe(t *testing.T) {
	repo := new(pauseStore)
	config := func(key, url string) Configuration {
		return Configure(Snapshot{}, map[string]Connection{
			"image": {BaseURL: url, APIKey: key}, "text": {BaseURL: url, APIKey: key}, "voice": {BaseURL: url, APIKey: key}, "different": {BaseURL: url, APIKey: "other"},
		}, "")
	}
	c := config("one", "https://example.invalid")
	g, err := OpenAvailability(t.Context(), repo, c, 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(5000, 0)
	g.now = func() time.Time { return now }
	text := g.Bind("text")
	for _, e := range []error{context.DeadlineExceeded, &llm.HTTPError{StatusCode: 429, ResponseSummary: "rate limit"}, &llm.HTTPError{StatusCode: 500, ResponseSummary: "insufficient_quota"}} {
		text.Report(e)
		if !g.Available("image") {
			t.Fatal(e)
		}
	}
	g.Bind("image").Report(media.ErrImageQuota)
	if g.Available("voice") || g.Available("text/m") || !g.Available("different") {
		t.Fatal("wrong accounts blocked")
	}
	bg := quota.Background(t.Context(), g.Available)
	if _, err := text.Start(bg); !errors.Is(err, quota.ErrPaused) {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	var n atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			finish, err := text.Start(bg)
			if err == nil {
				n.Add(1)
				finish(context.DeadlineExceeded)
			}
		})
	}
	group.Wait()
	if n.Load() != 1 || repo.p.Delay != 600 || g.Available("image") {
		t.Fatal(n.Load(), repo.p)
	}
	g.Bind("voice").Report(nil)
	if !g.Available("text") || repo.p.Delay != 0 {
		t.Fatal("foreground recovery")
	}
	text.Report(quota.ErrExhausted)
	g.Install(config("new", "https://example.invalid"), 2)
	text.Report(quota.ErrExhausted)
	if !g.Available("text") {
		t.Fatal("stale connection")
	}
	g.Bind("text").Report(quota.ErrExhausted)
	g.Install(config("new", "https://other.invalid"), 3)
	if !g.Available("image") {
		t.Fatal("address change")
	}
}

type resetQuota struct{ at time.Time }

func (e resetQuota) Error() string         { return "limit" }
func (e resetQuota) QuotaExhausted() bool  { return true }
func (e resetQuota) QuotaReset() time.Time { return e.at }

func TestExternalQuotaResetAndAliases(t *testing.T) {
	repo := new(pauseStore)
	g, err := OpenAvailability(t.Context(), repo, Configuration{Snapshot: Snapshot{Accounts: []Account{{ID: "@codex", ProviderIDs: []string{"@codex", "@one", "@two"}}}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(500, 0)
	g.now = func() time.Time { return now }
	g.Bind("@one").Report(resetQuota{now.Add(time.Hour)})
	if repo.p.Next != 4100 || g.Available("@two") || !g.Available("builtin") {
		t.Fatal(repo.p)
	}
	now = now.Add(time.Hour)
	if !g.Available("@one") {
		t.Fatal("did not resume")
	}
}
