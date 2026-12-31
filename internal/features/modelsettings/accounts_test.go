package modelsettings

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func TestAccountsAndQuotaCache(t *testing.T) {
	const key = "fixture-private-secret"
	connections := map[string]Connection{
		"b": {BaseURL: "https://api.minimaxi.com/v1", APIKey: key, UsedBySecurity: true},
		"a": {BaseURL: "https://API.MINIMAX.CN:443/v1", APIKey: key, UsedBySecurity: true},
		"c": {BaseURL: "https://api.minimax.cn/", APIKey: "other"},
		"d": {BaseURL: "https://api.minimax.cn.example.com", Name: "custom name", APIKey: key},
		"e": {BaseURL: "http://[::1]/v1"},
		"f": {BaseURL: "http://127.0.0.2/v1"},
		"g": {BaseURL: "https://api.openai.com", APIKey: key},
	}
	cfg := Configure(Snapshot{Revision: 4, Roles: []RoleStatus{{ID: data.Main, ProviderID: "a"}, {ID: data.Summary, ProviderID: "b"}}}, connections, "")
	first := cfg.Accounts[0]
	if len(cfg.Accounts) != 6 || first.ID != "a" || !slices.Equal(first.ProviderIDs, []string{"a", "b"}) || first.Vendor != "minimax" || first.Name == cfg.Accounts[1].Name || first.Editable || first.Reason == "" || !first.Quota || !slices.Equal(first.Roles, []data.Role{data.Main, data.Summary}) {
		t.Fatal(cfg.Accounts)
	}
	if cfg.Accounts[2].Name != "custom name" || cfg.Accounts[2].Vendor != "custom" || cfg.Accounts[3].Vendor != "local" || cfg.Accounts[4].Vendor != "local" || !cfg.Vendors[len(cfg.Vendors)-1].Custom {
		t.Fatal(cfg.Accounts)
	}
	raw, _ := json.Marshal(cfg)
	if strings.Contains(string(raw), key) {
		t.Fatal("configuration exposed credentials")
	}
	calls := 0
	s := New(fixedSource{cfg}, nil, nil, func(ctx context.Context, k string) data.Quota {
		calls++
		if k != key {
			t.Fatal("used unrelated credential")
		}
		return data.Quota{Status: "ok"}
	})
	if _, err := s.Delete(t.Context(), 4, "a"); !errors.Is(err, data.ErrInUse) || err.Error() != "账号正在使用（主对话、摘要、安全检查）" {
		t.Fatal(err)
	}
	if _, err := s.ReplaceKey(t.Context(), 4, "a", "new"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	for _, refresh := range []bool{false, false, true, false} {
		q, err := s.Quota(t.Context(), "a", refresh)
		if err != nil || q.Status != "ok" || q.FetchedAt.IsZero() {
			t.Fatal(q, err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	s.quotas["a"].result.FetchedAt = time.Now().Add(-6 * time.Minute)
	_, _ = s.Quota(t.Context(), "a", false)
	if q, err := s.Quota(t.Context(), "g", true); err != nil || q.Status != "unsupported" || q.Reason == "" || calls != 3 {
		t.Fatal(q, err, calls)
	}
	for _, a := range Configure(cfg.Snapshot, connections, "只读").Accounts {
		if a.Editable {
			t.Fatal(a)
		}
	}
}

func TestAccountInUseRoleNames(t *testing.T) {
	snap := Snapshot{Revision: 1}
	for _, role := range []data.Role{data.Main, data.Background, data.Summary, data.Browser, data.Speech, data.Call, data.Synthesis, data.Image, data.Video} {
		snap.Roles = append(snap.Roles, RoleStatus{ID: role, ProviderID: "p"})
	}
	cfg := Configure(snap, map[string]Connection{"p": {BaseURL: "https://api.openai.com/v1"}}, "")
	s := New(fixedSource{cfg}, nil, nil, nil)
	_, err := s.Delete(t.Context(), 1, "p")
	if !errors.Is(err, data.ErrInUse) || err.Error() != "账号正在使用（主对话、后台任务、摘要、浏览、听写、实时通话、播报、图像生成、视频生成）" {
		t.Fatal(err)
	}
}

func TestUsageByLocalDay(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 12, 16, 0, 0, 0, 0, loc)
	var hours []data.Hour
	for _, id := range []string{"a", "b", "deleted"} {
		for _, n := range []int{23, 24} {
			hours = append(hours, data.Hour{Start: first.UTC().Add(time.Duration(n) * time.Hour), Provider: id, Model: "m", Counts: data.Counts{Calls: 2, Failed: 1, InputTokens: 8, CachedInputTokens: 3, OutputTokens: 4, ReasoningTokens: 2}})
		}
	}
	result := aggregate([]Account{{ID: "a", ProviderIDs: []string{"a", "b"}}}, hours, first, 7, nil)
	u := result.Accounts[0]
	if u.Calls != 8 || u.Failed != 4 || u.InputTokens != 32 || u.OutputTokens != 16 || u.CachedInputTokens != 12 || u.ReasoningTokens != 8 || len(u.Models) != 1 || u.Models[0].Counts != u.Counts || len(u.Daily) != 7 || u.Daily[0].Calls != 4 || u.Daily[1].Calls != 4 || u.Daily[6].Calls != 0 || u.Daily[6].Date != "2026-12-22" {
		t.Fatal(result)
	}
}

func TestSetupProtectedAccountSources(t *testing.T) {
	cfg := Configuration{Snapshot: Snapshot{Revision: 1, Roles: []RoleStatus{{ID: data.Main, ProviderID: "shared", ModelID: "base", Editable: true}}, Accounts: []Account{{ID: "shared", ProviderIDs: []string{"shared", "other", "review", "override"}}}}, Connections: map[string]Connection{}, pending: map[string][]string{"shared": {"pending"}}}
	for _, id := range []string{"shared", "other", "review", "override", "pending"} {
		cfg.Connections[id] = Connection{APIKey: "fixture", UsedBySecurity: id == "shared" || id == "review", ReadOnly: id == "override"}
		cfg.Providers = append(cfg.Providers, Provider{ID: id, Available: true, Roles: []data.Role{data.Main}})
	}
	v := cfg.setupBase()
	if !slices.Equal(v.Roles[data.Main].Options, []string{"p1", "p2"}) || v.providers["p1"] != "shared" || v.providers["p2"] != "other" {
		t.Fatal(v.Roles[data.Main])
	}
	cfg.ReadOnly = "private startup detail"
	v = cfg.setupBase()
	if len(v.Roles[data.Main].Options) != 0 || !strings.Contains(v.Roles[data.Main].EmptyReason, "只读") || strings.Contains(v.Roles[data.Main].EmptyReason, cfg.ReadOnly) {
		t.Fatal(v.Roles[data.Main])
	}
}
