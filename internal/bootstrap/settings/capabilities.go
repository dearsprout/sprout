package settings

import (
	"context"
	"log/slog"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
)

// Download outside the publication lock. Rebind only after validating the entire candidate.
func (s LiveModels) refreshCapabilities(ctx context.Context, base, model string) bool {
	current := s.Catalogs.Load().Routes.Config
	if model == "" {
		found := false
		for _, p := range current.ModelProviders {
			if (p.Protocol == "chat_completions" || p.Protocol == "responses") && modelsettings.PublicProvider(p.BaseURL) != "" {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if model != "" {
		if _, ok := current.Capabilities.Lookup(modelsettings.PublicProvider(base), model); ok {
			return false
		}
	}
	next, raw, err := current.Capabilities.Refresh(ctx, current.Route.EndpointTransport)
	if err != nil {
		slog.Warn("public model metadata refresh failed", "error", err)
		return true
	}
	if next == nil {
		return true
	}
	err = s.Catalogs.Update(func(old *assembled) (*assembled, error) {
		cfg := old.Routes.Config
		cfg.Capabilities = next
		if err := cfg.resolveModelProviders(); err != nil {
			return nil, err
		}
		routes, err := BuildModelRoutes(cfg)
		if err != nil {
			return nil, err
		}
		client, providers, err := TextClient(cfg)
		if err != nil {
			return nil, err
		}
		routes.Local = old.Routes.Local
		routes.AssistantName = old.Routes.AssistantName
		if routes.vision == nil {
			routes.vision = old.Routes.vision
		}
		bound, err := bindModels(old.catalog, routes, s.Checks, old.search)
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if err = inference.StoreCapabilities(cfg.Home, raw); err != nil {
			return nil, err
		}
		routes.Bind(s.Availability, providers)
		s.Client.Install(client)
		routes.Settings.RuntimeSources = old.Routes.Settings.RuntimeSources
		return bound, nil
	})
	if err != nil {
		slog.Warn("public model metadata not applied", "error", err)
	}
	return true
}
