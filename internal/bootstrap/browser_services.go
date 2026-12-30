package bootstrap

import (
	"context"
	"path/filepath"

	"github.com/dearsprout/sprout/internal/adapters/chromium"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"
	securitycontract "github.com/dearsprout/sprout/internal/security/review"
)

func browserServices(ctx context.Context, cfg settings.Options, judge securitycontract.EgressReviewer) (*chromium.Launcher, *documentpdf.Exporter) {
	profiles := filepath.Join(cfg.Home, "browser-profiles")
	launcher := chromium.NewManaged(ctx, cfg.Home, chromium.Config{Executable: cfg.BrowserPath, ProfileDir: profiles, Network: cfg.Route, UserAgent: cfg.BrowserUserAgent, RequestScreen: func(ctx context.Context, url string, headers map[string]string) error {
		if session, work := browser.WindowOwner(ctx); session != "" {
			ctx = securitycontract.WithIdentity(ctx, securitycontract.Scope{SessionID: session, WorkID: work})
		}
		return securitycontract.RequirePass(judge.ReviewOutbound(ctx, securitycontract.OutboundInput{URL: url, Headers: headers}))
	}}, cfg.Route.InstallTransport())
	return launcher, documentpdf.New(launcher)
}
