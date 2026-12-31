package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/assistant"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	review "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type ModelRoutes struct {
	Local         *speech.Local
	AssistantName func() string
	vision        map[string]map[string]bool
	Quota         map[string]modelsettings.Route
	Config        Options
	Settings      modelsettings.Configuration
	Call          *realtime.RealtimeProvider
	ASR           *speech.ASR
}

func BuildModelRoutes(cfg Options) (*ModelRoutes, error) {
	m := &ModelRoutes{Config: cfg}
	snap := modelsettings.Snapshot{Revision: cfg.ConfigRevision, Providers: []modelsettings.Provider{}}
	connections := map[string]modelsettings.Connection{}
	readOnly := ""
	if cfg.ModelOverride {
		readOnly = "启动参数或环境变量覆盖了岗位配置"
	} else if cfg.ConfigRevision == 0 {
		readOnly = "缺少配置文件"
	}
	choices := map[data.Role]config.ModelSelection{data.Speech: cfg.Models.Speech, data.Call: cfg.Models.Call, data.Synthesis: cfg.Models.Synthesis, data.Image: cfg.Models.Image, data.Video: cfg.Models.Video}
	for name := range cfg.Models.TextRoles() {
		r := cfg.Models.TextRole(name)
		choices[data.Role(name)] = config.ModelSelection{Provider: r.Provider, Model: r.Model}
	}
	roles := []data.Role{data.Main, data.Background, data.Summary, data.Browser, data.Speech, data.Call, data.Synthesis, data.Image, data.Video}
	for _, id := range cfg.providerIDs() {
		p := cfg.ModelProviders[id]
		c := modelsettings.Connection{ID: id, Name: p.Name, Protocol: p.Protocol, BaseURL: p.BaseURL, APIKey: p.APIKey, ReadOnly: cfg.ProviderOverrides[id]}
		for _, provider := range cfg.ReviewProviders {
			if provider == id {
				c.UsedBySecurity = true
				break
			}
		}
		connections[id] = c
		allowed := modelsettings.ProviderRoles(p.Protocol)
		if len(allowed) == 0 || !slices.Contains(roles, allowed[0]) {
			continue
		}
		item := modelsettings.Provider{ID: id, Name: p.Name, Protocol: p.Protocol, Roles: allowed, Available: p.APIKey != "" || modelsettings.LocalText(p.Protocol, p.BaseURL), Models: []modelsettings.Candidate{}}
		if item.Name == "" {
			item.Name = id
		}
		if !item.Available {
			item.Reason = "未配置提供商密钥"
		}
		if allowed[0] == data.Speech {
			streaming := p.Protocol != "bailian-token-plan-asr"
			item.Streaming = &streaming
		}
		for _, spec := range p.Models {
			item.Models = append(item.Models, modelsettings.Candidate{ID: spec.Name})
		}
		for _, role := range allowed {
			sel := choices[role]
			if role == data.Speech && sel.Provider == data.LocalProvider {
				sel = cfg.remoteSpeech()
			}
			candidate := modelsettings.Candidate{ID: sel.Model}
			if sel.Provider == id && sel.Model != "" && !slices.Contains(item.Models, candidate) {
				item.Models = append(item.Models, candidate)
			}
		}
		for _, name := range config.TextRoleNames() {
			if cfg.Roles[name].Model == "" || cfg.ResolveRole(name).External() {
				continue
			}
			b := cfg.BuiltinRole(name)
			candidate := modelsettings.Candidate{ID: b.Model}
			if b.Provider == id && !slices.Contains(item.Models, candidate) {
				item.Models = append(item.Models, candidate)
			}
		}
		snap.Providers = append(snap.Providers, item)
	}
	streaming := false
	local := modelsettings.Provider{ID: data.LocalProvider, Name: "本机 Qwen3-ASR 0.6B", Protocol: "local-qwen-asr", Roles: []data.Role{data.Speech}, Models: []modelsettings.Candidate{{ID: data.LocalModel}}, Available: speech.LocalSupported, Streaming: &streaming}
	if !local.Available {
		local.Reason = data.ErrLocalUnsupported.Error()
	}
	snap.Providers = append(snap.Providers, local)
	for _, role := range roles {
		sel := choices[role]
		r := modelsettings.RoleStatus{ID: role, ProviderID: sel.Provider, ModelID: sel.Model}
		for _, p := range snap.Providers {
			if p.Available && slices.Contains(p.Roles, role) {
				r.Editable = true
				if sel.Provider == p.ID && sel.Model != "" {
					r.Available = true
				}
			}
		}
		switch {
		case readOnly != "":
			r.Editable = false
			r.Reason = readOnly
		case !r.Editable:
			r.Reason = "未配置可用的提供商"
		}
		snap.Roles = append(snap.Roles, r)
	}
	m.Settings = modelsettings.Configure(snap, connections, readOnly)
	m.Settings.ReadLocal = m.localStatus
	m.Settings.IncludeTemplates(modelsettings.ProviderRoles)
	m.bindRoles()
	if v := cfg.remoteSpeech(); cfg.ModelProviders[v.Provider].APIKey != "" {
		var err error
		m.ASR, err = speech.NewASR(cfg.asrConfig(cfg.ModelProviders[v.Provider], v.Model))
		if err != nil {
			return nil, err
		}
	}
	if v := cfg.Models.Call; cfg.ModelProviders[v.Provider].APIKey != "" {
		var err error
		call := cfg.callConfig(cfg.ModelProviders[v.Provider], v.Model)
		m.Call, err = realtime.NewRealtimeProvider(call)
		if err != nil {
			return nil, err
		}
	}
	return m, nil
}

type LiveModels struct {
	Availability *modelsettings.Availability
	Observe      llm.Observer
	Catalogs     *registry.Live[assembled]
	Client       *llm.Client
	Checks       review.Reviewers
}

func (s LiveModels) ModelService(usage modelsettings.UsageRepository) *modelsettings.Service {
	transport := s.Catalogs.Load().Routes.Config.Route.EndpointTransport
	svc := modelsettings.New(s, func(endpoint, key string) modelsettings.ListModels {
		return inference.NewModelDirectory(endpoint, key, transport).List
	}, usage, inference.MiniMaxQuota(transport))
	svc.RefreshCapabilities = s.refreshCapabilities
	return svc
}
func (s LiveModels) Current() modelsettings.Configuration {
	return s.Catalogs.Load().Routes.currentSettings()
}

func (s LiveModels) ensureProvider(raw []byte, cfg Options, provider string) ([]byte, error) {
	if _, exists := cfg.ModelProviders[provider]; exists || provider == data.LocalProvider {
		return raw, nil
	}
	c, ok := s.Current().Connections[provider]
	if !ok || c.APIKey == "" {
		return nil, modelsettings.ErrUnavailable
	}
	return config.EditProviders(raw, []config.ProviderEntry{{ID: c.ID, Name: c.Name, Protocol: c.Protocol, BaseURL: c.BaseURL, APIKey: c.APIKey, Voice: c.Voice}}, nil, nil)
}

func (s LiveModels) checkProviders(cfg, candidate Options, provider string) error {
	providers := maps.Clone(candidate.ModelProviders)
	if _, exists := cfg.ModelProviders[provider]; provider != "" && provider != data.LocalProvider && !exists {
		c := s.Current().Connections[provider]
		added := providers[provider]
		if added.BaseURL != c.BaseURL || added.Protocol != c.Protocol || added.APIKey != c.APIKey || added.Voice != c.Voice || !reflect.DeepEqual(cfg.Security, candidate.Security) {
			return recorderr.ErrConflict
		}
		delete(providers, provider)
	}
	if !maps.EqualFunc(providers, cfg.ModelProviders, func(a, b config.ModelProvider) bool { return reflect.DeepEqual(a, b) }) {
		return recorderr.ErrConflict
	}
	return nil
}

func (s LiveModels) Save(ctx context.Context, role data.Role, provider, model string, revision int64) (modelsettings.Configuration, error) {
	return s.publish(ctx, revision, func(raw []byte, cfg Options) ([]byte, error) {
		raw, err := s.ensureProvider(raw, cfg, provider)
		if err != nil {
			return nil, err
		}
		if role == data.Speech {
			raw, err = editPreviousSpeech(raw, cfg, provider)
			if err != nil {
				return nil, err
			}
		}
		c := s.Current().Connections[provider]
		p := config.ModelProvider{Protocol: c.Protocol, BaseURL: c.BaseURL}
		previous := cfg.Models.TextRoles()[string(role)]
		var omit []string
		spec, preset := cfg.textSpec(p, model)
		if previous.Thinking != "" && (p.Protocol == "responses" || preset && !slices.Contains(spec.Thinking, previous.Thinking)) {
			omit = append(omit, "thinking")
		}
		if previous.ImageInput && preset && !slices.Contains(spec.Inputs, "image") {
			omit = append(omit, "image_input")
		}
		if role == data.Image && cfg.Roles["image"].External() {
			raw, err = config.EditAssignment(raw, "image", config.Role{}, "", false)
			if err != nil {
				return nil, err
			}
		}
		name := string(role)
		if role != data.Image && cfg.ResolveRole(name).External() && cfg.Source("roles."+name+".builtin") == "default" {
			return config.EditSetting(raw, []string{"roles", name, "builtin"}, map[string]string{"provider": provider, "model": model})
		}
		return config.EditModel(raw, name, provider, model, omit...)
	}, func(cfg Options, routes *ModelRoutes, client *llm.Client) error {
		candidate := routes.Config
		if err := s.checkProviders(cfg, candidate, provider); err != nil {
			return err
		}
		if role == data.Image && candidate.Roles["image"].External() {
			return recorderr.ErrConflict
		}
		if !slices.ContainsFunc(routes.Settings.Roles, func(r modelsettings.RoleStatus) bool {
			return r.ID == role && r.Available && r.ProviderID == provider && r.ModelID == model
		}) {
			return modelsettings.ErrUnavailable
		}
		if r, ok := candidate.Models.TextRoles()[string(role)]; ok && r.Thinking != "" {
			spec, found := client.Model(r.Provider + "/" + r.Model)
			if !found || !slices.Contains(spec.Thinking, r.Thinking) {
				return fmt.Errorf("%w: roles.%s: unsupported thinking mode", recorderr.ErrInvalid, role)
			}
		}
		return nil
	})
}

func (s LiveModels) Edit(ctx context.Context, revision int64, change modelsettings.Change) (modelsettings.Configuration, error) {
	entries := make([]config.ProviderEntry, 0, len(change.Add))
	for _, c := range change.Add {
		entries = append(entries, config.ProviderEntry{ID: c.ID, Name: c.Name, Protocol: c.Protocol, BaseURL: c.BaseURL, APIKey: c.APIKey, Voice: c.Voice, Models: c.Models})
	}
	return s.publish(ctx, revision, func(raw []byte, cfg Options) ([]byte, error) {
		if change.Key == nil && slices.Contains(change.IDs, cfg.LocalSpeech.Previous.Provider) {
			var err error
			raw, err = config.EditLocalSpeech(raw, "previous", map[string]string{})
			if err != nil {
				return nil, err
			}
		}
		raw, err := config.EditProviders(raw, entries, change.IDs, change.Key)
		if err != nil {
			return nil, err
		}
		for _, role := range s.Current().Roles {
			v, ok := change.Presets[role.ID]
			if !ok {
				continue
			}
			edited, e := config.EditModel(slices.Clone(raw), string(role.ID), v.ProviderID, v.ModelID)
			if e != nil {
				if role.ID == data.Main || role.ID == data.Background || role.ID == data.Summary {
					return nil, e
				}
				delete(change.Presets, role.ID)
				continue
			}
			raw = edited
		}
		return raw, nil
	}, func(cfg Options, routes *ModelRoutes, _ *llm.Client) error {
		candidate := routes.Config
		expected := cfg.Models
		for role, v := range change.Presets {
			if !slices.ContainsFunc(change.Add, func(p modelsettings.Connection) bool {
				return p.ID == v.ProviderID && slices.Contains(modelsettings.ProviderRoles(p.Protocol), role)
			}) || cfg.ResolveRole(string(role)).External() || cfg.Roles[string(role)].Model != "" {
				return recorderr.ErrConflict
			}
			if text := map[data.Role]*config.TextSelection{data.Main: &expected.Main, data.Background: &expected.Background, data.Summary: &expected.Summary, data.Browser: &expected.Browser}[role]; text != nil {
				if *text != (config.TextSelection{}) {
					return recorderr.ErrConflict
				}
				text.Provider, text.Model = v.ProviderID, v.ModelID
			} else {
				media := map[data.Role]*config.ModelSelection{data.Speech: &expected.Speech, data.Call: &expected.Call, data.Synthesis: &expected.Synthesis, data.Image: &expected.Image, data.Video: &expected.Video}[role]
				if media == nil || *media != (config.ModelSelection{}) {
					return recorderr.ErrConflict
				}
				media.Provider, media.Model = v.ProviderID, v.ModelID
			}
		}
		if expected != candidate.Models || !maps.Equal(cfg.Roles, candidate.Roles) || !reflect.DeepEqual(cfg.Security, candidate.Security) {
			return recorderr.ErrConflict
		}
		for _, id := range change.IDs {
			p, ok := candidate.ModelProviders[id]
			if change.Key == nil && ok || change.Key != nil && (!ok || p.APIKey != *change.Key) {
				return recorderr.ErrConflict
			}
		}
		for _, p := range entries {
			v, ok := candidate.ModelProviders[p.ID]
			if !ok || v.APIKey != p.APIKey || v.BaseURL != p.BaseURL || v.Protocol != p.Protocol {
				return recorderr.ErrConflict
			}
		}
		return nil
	})
}

type modelFile struct {
	*os.File
	info     os.FileInfo
	revision int64
}

func lockModels(cfg Options, revision int64) (*modelFile, error) {
	if cfg.ModelOverride {
		return nil, modelsettings.ErrUnavailable
	}
	return lockConfig(cfg, revision)
}
func lockConfig(cfg Options, revision int64) (*modelFile, error) {
	if cfg.ConfigRevision == 0 {
		return nil, modelsettings.ErrUnavailable
	}
	if revision != cfg.ConfigRevision {
		return nil, recorderr.ErrConflict
	}
	f, err := os.OpenFile(cfg.ConfigPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, recorderr.ErrConflict
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, recorderr.ErrConflict
	}
	return &modelFile{f, info, revision}, nil
}

func (f *modelFile) read() ([]byte, error) {
	current, err := os.Lstat(f.Name())
	if err != nil || !os.SameFile(f.info, current) || current.Mode() != f.info.Mode() || current.Size() != f.info.Size() {
		return nil, recorderr.ErrConflict
	}
	raw := make([]byte, current.Size())
	if _, err = f.ReadAt(raw, 0); err != nil || config.FileRevision(raw) != f.revision {
		return nil, recorderr.ErrConflict
	}
	return raw, nil
}

// publish serializes all file edits with catalog publication. All fallible
// assembly steps finish before the rename. The in-memory publish cannot fail.
func (s LiveModels) publish(ctx context.Context, revision int64, edit func([]byte, Options) ([]byte, error), check func(Options, *ModelRoutes, *llm.Client) error) (modelsettings.Configuration, error) {
	return s.publishConfig(ctx, revision, edit, check, nil)
}

// Ordinary settings have per-field override checks and can also publish to
// the browser launcher or schedule. Model settings retain the section lock.
type configCommit func(Options, func() error) error

func (s LiveModels) publishConfig(ctx context.Context, revision int64, edit func([]byte, Options) ([]byte, error), check func(Options, *ModelRoutes, *llm.Client) error, commit configCommit) (modelsettings.Configuration, error) {
	var saved modelsettings.Configuration
	err := s.Catalogs.Update(func(old *assembled) (*assembled, error) {
		cfg := old.Routes.Config
		lock := lockModels
		if commit != nil {
			lock = lockConfig
		}
		f, err := lock(cfg, revision)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		raw, err := f.read()
		if err != nil {
			return nil, err
		}
		edited, err := edit(raw, cfg)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
		}
		tmp, err := os.CreateTemp(filepath.Dir(cfg.ConfigPath), ".model-*.yaml")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		if _, err = tmp.Write(edited); err == nil {
			err = tmp.Chmod(f.info.Mode().Perm())
		}
		if err == nil {
			err = tmp.Sync()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
		candidate, err := Load(cfg.Home, tmp.Name(), cfg.Overrides)
		if err == nil && candidate.Models.Main.Provider != "" {
			err = ModelConfiguration(candidate)
		}
		if err != nil {
			// Inputs at the configuration boundary may contain credentials. Only
			// model validation diagnostics are safe to return.
			reason := "配置校验失败"
			if strings.HasPrefix(err.Error(), "roles.") || strings.HasPrefix(err.Error(), "runtimes.") || strings.HasPrefix(err.Error(), "model_providers.") || strings.HasPrefix(err.Error(), "model endpoint,") {
				reason = err.Error()
			}
			return nil, fmt.Errorf("%w: %s", recorderr.ErrInvalid, reason)
		}
		if candidate.InstanceID != cfg.InstanceID || candidate.ModelOverride && commit == nil {
			return nil, recorderr.ErrConflict
		}
		candidate.ConfigPath = cfg.ConfigPath
		candidate.Sources["settings.home"], candidate.Sources["settings.config"] = cfg.Sources["settings.home"], cfg.Sources["settings.config"]
		candidate.Route = cfg.Route
		candidate.Maintenance = cfg.Maintenance
		routes, err := BuildModelRoutes(candidate)
		if err != nil {
			return nil, fmt.Errorf("%w: 音频配置无效", recorderr.ErrInvalid)
		}
		client, providers, err := TextClient(candidate)
		if err != nil {
			return nil, fmt.Errorf("%w: 模型能力配置无效", recorderr.ErrInvalid)
		}
		if err = check(cfg, routes, client); err != nil {
			return nil, err
		}
		routes.Local, routes.AssistantName = old.Routes.Local, old.Routes.AssistantName
		if routes.vision == nil {
			routes.vision = old.Routes.vision
		}
		next, err := bindModels(old.catalog, routes, s.Checks, old.search)
		if err != nil {
			return nil, fmt.Errorf("%w: 无法装配新岗位", recorderr.ErrInvalid)
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		rename := func() error {
			if _, err := f.read(); err != nil {
				return err
			}
			return os.Rename(tmp.Name(), cfg.ConfigPath)
		}
		if commit != nil {
			err = commit(candidate, rename)
		} else {
			err = rename()
		}
		if err != nil {
			return nil, err
		}
		var retired []string
		for id, p := range cfg.ModelProviders {
			if current, ok := candidate.ModelProviders[id]; !ok || current.APIKey != p.APIKey {
				retired = append(retired, id)
			}
		}
		s.Availability.Install(routes.AvailabilityConfig(), FileStamp(cfg.ConfigPath))
		routes.Bind(s.Availability, providers)
		s.Client.Install(client, retired...)
		routes.SelectLocal()
		saved = routes.currentSettings()
		return next, nil
	})
	return saved, err
}

type MediaRoutesKey struct{}

// Bind once for the entire work, including separate runs and media tool calls.
// Only the context retains these connections. No credentials enter the snapshot.
func (s LiveModels) Resolve(ctx context.Context, snap prompt.Snapshot) (context.Context, assistant.Registry, error) {
	routes := s.Catalogs.Load().Routes
	ctx = context.WithValue(s.Client.Pin(ctx), MediaRoutesKey{}, routes)
	defs, err := restoreConfiguredAgents(routes.Config, s.Checks)(snap)
	return ctx, defs, err
}

func (s LiveModels) mediaProvider(ctx context.Context, id string) config.ModelProvider {
	if routes, ok := ctx.Value(MediaRoutesKey{}).(*ModelRoutes); ok {
		return routes.Config.ModelProviders[id]
	}
	return s.Catalogs.Load().Routes.Config.ModelProviders[id]
}

func (s LiveModels) Available() bool { return s.Catalogs.Load().Routes.Config.Synthesis.Available() }
func (s LiveModels) Synthesize(ctx context.Context, text string) ([]byte, error) {
	routes := s.Catalogs.Load().Routes
	client := routes.Config.Synthesis
	if !client.Available() {
		return nil, errors.New("speech unavailable")
	}
	body, err := client.Synthesize(ctx, text)
	routes.Quota[routes.Config.Models.Synthesis.Provider].Report(err)
	return body, err
}
func (s LiveModels) GenerateSpeech(ctx context.Context, text, voice string) ([]byte, error) {
	routes, _ := ctx.Value(MediaRoutesKey{}).(*ModelRoutes)
	if routes == nil {
		routes = s.Catalogs.Load().Routes
	}
	client := routes.Config.Synthesis
	if !client.Available() {
		return nil, media.ErrSpeechUnavailable
	}
	finish, err := routes.Quota[routes.Config.Models.Synthesis.Provider].Start(ctx)
	if err != nil {
		return nil, err
	}
	body, err := client.GenerateSpeech(ctx, text, voice)
	return body, finish(err)
}

func (m *ModelRoutes) imageModel() agent.Model {
	if role := m.Config.Roles["image"]; role.External() {
		return agent.Model{Runtime: role.Runtime}
	}
	if sel := m.Config.Models.Image; sel.Provider != "" {
		return agent.Model{Ref: sel.Provider + "/" + sel.Model}
	}
	return agent.Model{}
}

type imageRoute struct {
	driver   external.ImageDriver
	config   inference.ImageConfig
	provider string
}

func (s LiveModels) imageRoute(ctx context.Context) imageRoute {
	routes, _ := ctx.Value(MediaRoutesKey{}).(*ModelRoutes)
	if routes == nil {
		routes = s.Catalogs.Load().Routes
	}
	image, _ := assistant.BoundMedia(ctx)
	if _, bound := assistant.BoundModel(ctx); !bound {
		if !routes.Config.Roles["image"].External() {
			return imageRoute{provider: routes.Config.Models.Image.Provider, config: routes.Config.Images}
		}
		image = routes.imageModel()
	}
	if image.Runtime != "" {
		driver, _ := routes.Driver(image.Runtime).(external.ImageDriver)
		return imageRoute{driver: driver, provider: RuntimeKey(image.Runtime)}
	}
	id, name, ok := strings.Cut(image.Ref, "/")
	if !ok {
		return imageRoute{}
	}
	p := routes.Config.ModelProviders[id]
	return imageRoute{provider: id, config: inference.ImageConfig{Protocol: p.Protocol, Endpoint: p.BaseURL, APIKey: p.APIKey, Model: name}}
}

func (s LiveModels) ImageProtocol(ctx context.Context) string {
	r := s.imageRoute(ctx)
	if r.driver != nil {
		return media.RuntimeImage
	}
	return inference.NewImages(r.config).ImageProtocol(ctx)
}

func (s LiveModels) GenerateImage(ctx context.Context, in media.ImageRequest) ([]byte, error) {
	r := s.imageRoute(ctx)
	finish, err := s.meter(ctx, r.provider)
	if err != nil {
		return nil, err
	}
	var body []byte
	model := r.config.Model
	start := time.Now()
	if r.driver != nil {
		model = "image_generation"
		body, err = generateRuntimeImage(ctx, r.driver, in)
	} else {
		s.configureMedia(&r.config)
		body, err = inference.NewImages(r.config).GenerateImage(ctx, in)
	}
	if s.Observe != nil && model != "" {
		s.Observe(llm.Call{Category: "image", Provider: r.provider, Model: model, Failed: err != nil, Duration: time.Since(start)})
	}
	return body, finish(err)
}

func (s LiveModels) configureMedia(cfg *inference.ImageConfig) {
	route := s.Catalogs.Load().Routes.Config.Route
	cfg.EndpointTransport = route.EndpointTransport
	cfg.PublicTransport = &http.Transport{DialContext: route.DialContext, DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 32 << 10}
	if s.Checks != nil {
		cfg.ScreenPublic = func(ctx context.Context, address string, headers map[string]string) error {
			return review.RequirePass(s.Checks.ReviewOutbound(ctx, review.OutboundInput{URL: address, Headers: headers}))
		}
	}
}

func (s LiveModels) videoConfig(ctx context.Context) inference.VideoConfig {
	if _, bound := assistant.BoundModel(ctx); !bound {
		return s.Catalogs.Load().Routes.Config.Videos
	}
	_, video := assistant.BoundMedia(ctx)
	id, name, ok := strings.Cut(video, "/")
	p := s.mediaProvider(ctx, id)
	if !ok || !slices.Contains(modelsettings.ProviderRoles(p.Protocol), data.Video) {
		return inference.VideoConfig{}
	}
	return inference.VideoConfig{Protocol: p.Protocol, Endpoint: p.BaseURL, APIKey: p.APIKey, Model: name}
}
func (s LiveModels) VideoProfile(ctx context.Context) media.VideoProfile {
	p := inference.NewVideos(s.videoConfig(ctx)).VideoProfile(ctx)
	_, video := assistant.BoundMedia(ctx)
	p.Provider, _, _ = strings.Cut(video, "/")
	return p
}

func (s LiveModels) VideoAvailable(ctx context.Context) bool {
	return inference.NewVideos(s.videoConfig(ctx)).Available()
}
func (s LiveModels) GenerateVideo(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
	cfg := s.videoConfig(ctx)
	_, video := assistant.BoundMedia(ctx)
	provider, _, _ := strings.Cut(video, "/")
	if provider == "" {
		provider = s.Catalogs.Load().Routes.Config.Models.Video.Provider
	}
	finish, err := s.meter(ctx, provider)
	if err != nil {
		return media.GeneratedVideo{}, err
	}
	s.configureMedia(&cfg)
	start := time.Now()
	result, err := inference.NewVideos(cfg).GenerateVideo(ctx, in)
	if s.Observe != nil && cfg.Model != "" && in.TaskID == "" {
		s.Observe(llm.Call{Category: "video", Provider: provider, Model: cfg.Model, Failed: err != nil, Duration: time.Since(start)})
	}
	return result, finish(err)
}

func (s LiveModels) saveServiceSetting(ctx context.Context, path []string, value any, publish func()) error {
	revision := s.Catalogs.Load().Routes.Config.ConfigRevision
	_, err := s.publishConfig(ctx, revision, func(raw []byte, _ Options) ([]byte, error) {
		return config.EditSetting(raw, path, value)
	}, func(_ Options, _ *ModelRoutes, _ *llm.Client) error { return nil }, func(_ Options, rename func() error) error {
		if err := rename(); err != nil {
			return err
		}
		if publish != nil {
			publish()
		}
		return nil
	})
	return err
}
