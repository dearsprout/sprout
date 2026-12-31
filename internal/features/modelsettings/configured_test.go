package modelsettings

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type fixedSource struct{ Configuration }

func (s fixedSource) ChangeLocalSpeech(context.Context, int64, data.LocalChange) (data.LocalSpeech, error) {
	panic("unexpected local speech edit")
}
func (s fixedSource) Current() Configuration { return s.Configuration }
func (s fixedSource) Assign(context.Context, int64, AssignmentChange) (Configuration, error) {
	panic("unexpected assignment")
}
func (s fixedSource) Edit(context.Context, int64, Change) (Configuration, error) {
	panic("unexpected edit")
}
func (s fixedSource) Save(context.Context, data.Role, string, string, int64) (Configuration, error) {
	panic("invalid selection reached file writer")
}

func TestDirectoryCacheRefreshAndValidation(t *testing.T) {
	src := fixedSource{Configure(Snapshot{Revision: 10, Roles: []RoleStatus{{ID: data.Main, ProviderID: "p", ModelID: "current", Editable: true}, {ID: data.Call, ProviderID: "off", ModelID: "voice"}}, Providers: []Provider{
		{ID: "p", Available: true, Roles: []data.Role{data.Main}, Models: []Candidate{{"current"}}},
		{ID: "q", Available: true, Roles: []data.Role{data.Main}, Models: []Candidate{{"fallback"}}},
		{ID: "off", Roles: []data.Role{data.Call}},
	}}, map[string]Connection{
		"p": {ID: "p", Protocol: "responses", BaseURL: "https://p.example.org", APIKey: "same"},
		"q": {ID: "q", Protocol: "chat_completions", BaseURL: "https://q.example.org", APIKey: "same"},
	}, "")}
	var a, b atomic.Int32
	lists := map[string]ListModels{
		"https://p.example.org/models": func(context.Context) ([]string, error) { a.Add(1); return []string{"current", "remote", "remote"}, nil },
		"https://q.example.org/models": func(context.Context) ([]string, error) {
			b.Add(1)
			return nil, errors.New("该提供商不支持列出模型")
		},
	}
	s := New(src, func(endpoint, key string) ListModels { return lists[endpoint] }, nil, nil)
	for _, force := range []bool{false, false, true, false} {
		snap, err := s.Snapshot(t.Context(), force)
		if err != nil || !slices.Equal(snap.Providers[0].Models, []Candidate{{"current"}, {"remote"}}) || len(snap.Providers[1].Models) != 1 || snap.Providers[1].Error == "" {
			t.Fatal(snap, err)
		}
	}
	if a.Load() != 2 || b.Load() != 2 {
		t.Fatal(a.Load(), b.Load())
	}
	s.directories["p"].fetched = time.Now().Add(-61 * time.Second)
	if _, err := s.Snapshot(t.Context(), false); err != nil || a.Load() != 3 || b.Load() != 2 {
		t.Fatal(err, a.Load(), b.Load())
	}
	if id, m, _ := s.CallChoice(t.Context()); id != "" || m != "" {
		t.Fatal("fell back from unavailable call provider")
	}
	for _, tc := range []struct {
		r    data.Role
		p, m string
		rev  int64
		err  error
	}{
		{data.Main, "p", "fallback", 10, recorderr.ErrInvalid}, {data.Main, "p", "remote", 9, recorderr.ErrConflict},
		{data.Main, "q", "remote", 10, data.ErrDirectoryUnavailable}, {data.Call, "off", "voice", 10, ErrUnavailable},
		{"missing", "q", "fallback", 10, recorderr.ErrNotFound}, {data.Main, "unknown", "remote", 10, recorderr.ErrNotFound},
	} {
		if _, err := s.Set(t.Context(), tc.r, tc.p, tc.m, tc.rev); !errors.Is(err, tc.err) {
			t.Fatal(tc, err)
		}
	}
}

func TestCapabilityRefreshOnDemand(t *testing.T) {
	calls := 0
	svc := Service{RefreshCapabilities: func(ctx context.Context, base, model string) bool {
		if model == "known" {
			return false
		}
		calls++
		return true
	}}
	svc.refresh(t.Context(), "base", "known")
	svc.refresh(t.Context(), "base", "missing")
	svc.refresh(t.Context(), "base", "missing")
	if calls != 1 {
		t.Fatal(calls)
	}
	svc.refresh(t.Context(), "", "")
	if calls != 2 {
		t.Fatal(calls)
	}
}
