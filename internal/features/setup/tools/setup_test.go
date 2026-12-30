package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	models "github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type localSource struct {
	models.Source
	data.LocalSpeech
	retries int
	entries []cc.Entry
	missing data.Role
}

func (s *localSource) Current() models.Configuration {
	cfg := models.Configuration{Snapshot: models.Snapshot{Revision: s.Revision}, ReadLocal: func() data.LocalSpeech { return s.LocalSpeech }}
	for _, id := range roles {
		cfg.Roles = append(cfg.Roles, models.RoleStatus{ID: id, Available: id != s.missing})
	}
	return cfg
}
func (s *localSource) ChangeLocalSpeech(_ context.Context, revision int64, v data.LocalChange) (data.LocalSpeech, error) {
	if revision != s.Revision || !v.Retry || !s.Selected {
		panic("unexpected local speech edit")
	}
	s.retries++
	s.State = data.Downloading
	return s.LocalSpeech, nil
}
func (s *localSource) List(context.Context) ([]cc.Entry, error) { return s.entries, nil }
func (s *localSource) Programs() []setup.Program                { return []setup.Program{} }
func (s *localSource) Install(context.Context, string, func()) (cc.Entry, bool, error) {
	panic("unexpected program install")
}

type waitStore struct {
	waits map[string]bool
}

func (s waitStore) WaitForConnector(_ context.Context, _ w.Work, id, _ string) error {
	s.waits[id] = true
	return nil
}
func (s waitStore) PendingInstalls(context.Context) ([]setup.InstallWait, error) { return nil, nil }
func (s waitStore) ResumeInstallChat(context.Context, setup.InstallWait) error {
	panic("unexpected resume")
}

func TestLocalInstallNeverSelects(t *testing.T) {
	src := &localSource{LocalSpeech: data.LocalSpeech{Revision: 17, Supported: true, State: data.NotDownloaded}}
	store := waitStore{waits: map[string]bool{}}
	service := Service{Store: store, Programs: src, Models: models.New(src, nil, nil, nil)}
	ctx := t.Context()
	if fact := service.guidance(ctx, w.Work{SessionKind: chat.SessionSideChat, Submission: w.Submission{Kind: "chat"}}); fact != "" {
		t.Fatal(fact)
	}
	invoke := func() setup.Item {
		v, err := service.install(ctx, a.Invocation{}, tool.Arguments{"item": []byte(`"local_qwen_asr"`)})
		if err != nil {
			t.Fatal(err)
		}
		return v.(installation).Item
	}
	if !invoke().RequiresSelection || src.Selected || src.retries != 0 || len(store.waits) != 0 {
		t.Fatal(src)
	}
	src.Selected = true
	src.State = data.Failed
	for range 2 {
		if invoke().State != data.Downloading || src.retries != 1 || !store.waits[setup.InstallWaitPrefix+data.LocalProvider] {
			t.Fatal(src)
		}
	}
}

func TestOnboardingOnlyPublicCapabilities(t *testing.T) {
	src := &localSource{missing: data.Speech, entries: []cc.Entry{
		{Definition: cc.Definition{Name: "可用", ID: "private"}, Available: true, State: cc.Connected, UnavailableReason: "/private"},
		{Definition: cc.Definition{Name: "需登录"}, Available: true, State: cc.Connected, NeedsReauth: true},
		{Definition: cc.Definition{Name: "不可用"}, State: cc.Connected},
		{Definition: cc.Definition{Name: "未连接"}, Available: true},
	}}
	service := Service{Programs: src, Models: models.New(src, nil, nil, nil)}
	caps := service.OnboardingCapabilities(t.Context())
	raw, err := json.Marshal(caps)
	if err != nil || !caps.Image || caps.Speech || len(caps.Missing) != 1 || caps.Missing[0] != "听写" || len(caps.Connectors) != 1 || caps.Connectors[0] != "可用" || strings.Contains(string(raw), "private") {
		t.Fatal(string(raw), err)
	}
}
