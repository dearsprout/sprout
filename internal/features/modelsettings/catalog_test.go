package modelsettings

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func TestPresetValidation(t *testing.T) {
	for _, v := range catalog {
		if !v.validPresets() {
			t.Fatal(v.ID)
		}
	}
	for _, id := range []string{"unknown", "qwen-audio-3.0-asr-flash", "qwen-image-3.0-pro"} {
		v := catalog[0]
		v.Presets = maps.Clone(v.Presets)
		v.Presets[data.Main] = []string{id}
		if v.validPresets() {
			t.Fatal(id)
		}
	}
}

func TestCatalogFiltering(t *testing.T) {
	for _, v := range catalog {
		for _, c := range v.Templates {
			if vendorFor(c.BaseURL).ID != v.ID || len(c.Models) != 0 || directoryEndpoint(c) != v.Directory {
				t.Fatalf("invalid template %s/%s", v.ID, c.ID)
			}
			if !slices.ContainsFunc(v.Builtin, func(id string) bool { return v.accepts(c.Protocol, id) }) {
				t.Fatalf("no built-in candidate for %s/%s", v.ID, c.ID)
			}
		}
	}
	plan := vendorFor("https://token-plan.cn-beijing.maas.aliyuncs.com")
	for id, want := range map[string]bool{"qwen-image-3.0-pro": true, "wan2.7-image": true, "wan2.7-image-pro": true, "qwen-image-2.0": false, "wan3.0-video": false, "qwen-plus": false} {
		if plan.accepts("bailian-token-plan-image", id) != want {
			t.Errorf("incorrect image candidate %s", id)
		}
	}
	open := vendorFor("wss://api.openai.com/v1/realtime")
	for id, want := range map[string]string{
		"future-model": "responses", "gpt-4o": "responses",
		"gpt-realtime": "openai-realtime", "gpt-realtime-2.1": "openai-realtime", "gpt-realtime-mini-2025-12-15": "openai-realtime",
		"gpt-4o-mini-transcribe": "openai-asr", "gpt-live-transcribe": "openai-asr", "whisper-1": "openai-asr",
		"gpt-image-1": "image_generation", "gpt-4o-transcribe-diarize": "", "gpt-4o-mini-tts": "", "gpt-audio": "",
		"gpt-4o-audio-preview": "", "gpt-realtime-translate": "", "gpt-realtime-transcribe": "", "gpt-live-translate": "",
		"text-embedding-3-small": "", "omni-moderation-latest": "", "dall-e-3": "", "sora-2": "", "gpt-4o-realtime-preview": "",
	} {
		for _, protocol := range []string{"responses", "openai-realtime", "openai-asr", "image_generation", "video_generation", "dashscope-omni"} {
			if open.accepts(protocol, id) != (protocol == want) {
				t.Errorf("wrong candidate %s for %s", id, protocol)
			}
		}
	}
	for _, tc := range []struct {
		host    string
		exclude []string
	}{
		{"api.minimax.cn", []string{"speech-02-hd", "music-2.6", "MiniMax-Hailuo-2.3", "image-01", "embo-01"}},
		{"token-plan.cn-beijing.maas.aliyuncs.com", []string{"qwen-image-3.0-pro", "wan2.7-image", "wan3.0-video", "happywan", "happyhorse-1.1-i2v", "text-embedding-v4", "qwen3-asr-flash-realtime", "decision-model"}},
	} {
		v := vendorFor("https://" + tc.host)
		for _, id := range tc.exclude {
			for _, protocol := range []string{"chat_completions", "image_generation", "video_generation", "bailian-token-plan-asr"} {
				if v.accepts(protocol, id) {
					t.Errorf("incompatible %s for %s", id, protocol)
				}
			}
		}
	}
}

func TestTokenPlanDirectorySharedAndFresh(t *testing.T) {
	const address = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/models"
	v := vendorFor(address)
	snap := Snapshot{Revision: 1, Roles: []RoleStatus{{ID: data.Main, Editable: true}}}
	connections := map[string]Connection{}
	for _, c := range v.Templates {
		c.APIKey = "fixture-token"
		connections[c.ID] = c
		p := Provider{ID: c.ID, Protocol: c.Protocol, Available: true, Models: []Candidate{}}
		if c.ID == "text" {
			p.Roles = []data.Role{data.Main}
			p.Models = []Candidate{{"current"}}
		}
		snap.Providers = append(snap.Providers, p)
	}
	src := fixedSource{Configure(snap, connections, "")}
	var calls atomic.Int32
	var fail atomic.Bool
	read := func(endpoint, key string) ListModels {
		if endpoint != address || key != "fixture-token" {
			t.Error("wrong endpoint or credential")
		}
		return func(ctx context.Context) ([]string, error) {
			calls.Add(1)
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 6*time.Second {
				t.Error("missing deadline")
			}
			if fail.Load() {
				return nil, errors.New("private upstream error")
			}
			return []string{"model-new", "qwen-audio-3.0-asr-flash", "qwen-audio-3.0-realtime-plus", "qwen-audio-3.0-tts-plus", "qwen-image-3.0-pro", "wan3.0-video", "text-embedding-v4", "qwen3-asr-flash-realtime"}, nil
		}
	}
	s := New(src, read, nil, nil)
	if calls.Load() != 0 {
		t.Fatal("startup fetched directory")
	}
	check := func(force bool) {
		got, err := s.Snapshot(t.Context(), force)
		if err != nil {
			t.Error(err)
			return
		}
		want := [][]Candidate{{{"current"}, {"model-new"}}, {{"qwen-audio-3.0-asr-flash"}}, {{"qwen-audio-3.0-realtime-plus"}}, {{"qwen-audio-3.0-tts-plus"}}, {{"qwen-image-3.0-pro"}, {"wan2.7-image"}, {"wan2.7-image-pro"}}, {{"happywan"}, {"happyhorse-1.1-t2v"}, {"happyhorse-1.1-i2v"}, {"happyhorse-1.1-r2v"}, {"wan3.0-video"}}}
		for i, p := range got.Providers {
			if p.Error != "" || !slices.Equal(p.Models, want[i]) {
				t.Errorf("bad projection %v", p)
			}
		}
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { check(false) })
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	d := s.directories[src.Accounts[0].ID]
	d.fetched = time.Now().Add(-59 * time.Second)
	check(false)
	if calls.Load() != 1 {
		t.Fatal("early expiry")
	}
	d.fetched = time.Now().Add(-60 * time.Second)
	check(false)
	check(true)
	if calls.Load() != 3 {
		t.Fatal("expiry or forced refresh", calls.Load())
	}
	fail.Store(true)
	for _, force := range []bool{true, false} {
		got, err := s.Snapshot(t.Context(), force)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range got.Providers {
			if p.Error != "模型目录查询失败" || len(p.Models) == 0 || slices.Contains(p.Models, Candidate{"model-new"}) {
				t.Fatal(p)
			}
		}
		for _, id := range []string{"current", "qwen3.8-flash"} {
			if !slices.Contains(got.Providers[0].Models, Candidate{id}) {
				t.Fatal("missing fallback", id)
			}
		}
	}
	if _, err := s.Set(t.Context(), data.Main, "text", "model-new", 1); !errors.Is(err, data.ErrDirectoryUnavailable) || calls.Load() != 4 {
		t.Fatal(err, calls.Load())
	}
	fail.Store(false)
	check(true)
	if calls.Load() != 5 {
		t.Fatal("refresh did not override failure")
	}
}

func TestSeparateCredentialsAndAudioOnlyAccount(t *testing.T) {
	const url = "wss://api.openai.com/v1/realtime"
	cfg := Configure(Snapshot{Revision: 1, Providers: []Provider{
		{ID: "a", Protocol: "openai-realtime", Available: true},
		{ID: "b", Protocol: "openai-realtime", Available: true},
	}}, map[string]Connection{
		"a": {ID: "a", BaseURL: url, Protocol: "openai-realtime", APIKey: "key-a"},
		"b": {ID: "b", BaseURL: url, Protocol: "openai-realtime", APIKey: "key-b"},
	}, "")
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	s := New(fixedSource{cfg}, func(endpoint, key string) ListModels {
		if endpoint != "https://api.openai.com/v1/models" {
			t.Error("unexpected endpoint")
		}
		return func(ctx context.Context) ([]string, error) {
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []string{map[string]string{"key-a": "gpt-realtime", "key-b": "gpt-realtime-mini"}[key]}, nil
		}
	}, nil, nil)
	got := make(chan Snapshot, 1)
	go func() { snap, _ := s.Snapshot(t.Context(), false); got <- snap }()
	for range 2 {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("accounts not fetched in parallel")
		}
	}
	close(release)
	snap := <-got
	for i, want := range []string{"gpt-realtime", "gpt-realtime-mini"} {
		if !slices.Equal(snap.Providers[i].Models, []Candidate{{want}}) {
			t.Fatal("mixed credentials", snap.Providers[i])
		}
	}
}

func TestCustomDirectoryEndpoints(t *testing.T) {
	for _, tc := range []struct{ protocol, base, want string }{
		{"chat_completions", "https://custom.example/v1/", "https://custom.example/v1/models"},
		{"responses", "http://localhost:8392/v1", "http://localhost:8392/v1/models"},
		{"openai-asr", "ws://localhost:8392/v1/realtime", "http://localhost:8392/v1/models"},
		{"openai-realtime", "wss://custom.example/v1/realtime", "https://custom.example/v1/models"},
		{"dashscope-asr", "wss://custom.example/live", ""},
		{"responses", "https://api.minimaxi.com/v1", "https://api.minimax.cn/v1/models"},
		{"responses", "https://api.minimax.cn.evil.example/v1", "https://api.minimax.cn.evil.example/v1/models"},
	} {
		if got := directoryEndpoint(Connection{Protocol: tc.protocol, BaseURL: tc.base}); got != tc.want {
			t.Errorf("%v: %s", tc, got)
		}
	}
}
