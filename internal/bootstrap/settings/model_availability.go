package settings

import (
	"context"
	"os"
	"strings"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

func FileStamp(path string) int64 {
	if info, err := os.Stat(path); err == nil {
		return info.ModTime().UnixNano()
	}
	return 0
}

type MeteredProvider struct {
	llm.Provider
	route modelsettings.Route
}

func (p *MeteredProvider) Complete(ctx context.Context, q llm.Request, sink llm.StreamSink) (llm.Response, error) {
	finish, err := p.route.Start(ctx)
	if err != nil {
		return llm.Response{}, err
	}
	result, err := p.Provider.Complete(ctx, q, sink)
	return result, finish(err)
}

// Validation precedes publication. The binding is filled before the client
// becomes reachable, and is immutable for the lifetime of a pinned request.
func TextClient(cfg Options) (*llm.Client, map[string]*MeteredProvider, error) {
	registrations := inference.Registrations(cfg.TextProviders)
	providers := map[string]*MeteredProvider{}
	for id, r := range registrations {
		p := &MeteredProvider{Provider: r.Provider}
		providers[id] = p
		r.Provider = p
		registrations[id] = r
	}
	client, err := llm.NewClient(registrations)
	return client, providers, err
}
func (m *ModelRoutes) Bind(g *modelsettings.Availability, providers map[string]*MeteredProvider) {
	for id, p := range providers {
		p.route = g.Bind(id)
	}
	m.Quota = map[string]modelsettings.Route{}
	for id := range m.Config.ModelProviders {
		m.Quota[id] = g.Bind(id)
	}
	for _, d := range m.Settings.RuntimeSources {
		d.ResumeAt = func() *time.Time { return g.ResumeAt("@" + d.Type) }
	}
	for name := range m.Config.Runtimes {
		m.Quota[RuntimeKey(name)] = g.Bind(RuntimeKey(name))
	}
	if m.ASR != nil {
		m.ASR.Report = m.Quota[m.Config.remoteSpeech().Provider].Report
	}
	if m.Call != nil {
		m.Call.Report = m.Quota[m.Config.Models.Call.Provider].Report
	}
}

func (s LiveModels) Background(ctx context.Context) context.Context {
	return quota.Background(ctx, func(ref string) bool {
		c := s.Catalogs.Load()
		if !strings.Contains(ref, "/") {
			switch ref {
			case "@image":
				ref = c.Routes.Config.Models.Image.Provider
				if role := c.Routes.Config.Roles["image"]; role.External() {
					ref = RuntimeKey(role.Runtime)
				}
			case "@video":
				ref = c.Routes.Config.Models.Video.Provider
			default:
				if def, ok := c.Agents[ref]; ok {
					ref = def.Agent.Model.Ref
					if name := def.Agent.Model.Runtime; name != "" && name != "builtin" {
						ref = RuntimeKey(name)
					}
				}
			}
		}
		return s.Availability.Available(ref)
	})
}

func (s LiveModels) meter(ctx context.Context, id string) (func(error) error, error) {
	routes, _ := ctx.Value(MediaRoutesKey{}).(*ModelRoutes)
	if routes == nil {
		routes = s.Catalogs.Load().Routes
	}
	return routes.Quota[id].Start(ctx)
}
