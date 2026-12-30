package http

import (
	"github.com/dearsprout/sprout/internal/security/approval"
	"net/http"
)

func newTestServer(store Store, cfg Config) http.Handler {
	r, _ := store.(approval.RuleStore)
	a, _ := store.(approval.ApprovalStore)
	g, _ := store.(approval.GrantStore)
	d, _ := store.(approval.DynamicStore)
	service := approval.NewManagement(r, a, g, d)
	if cfg.Permissions == nil && r != nil && a != nil {
		cfg.Permissions = service
	}
	if cfg.BrowserGrants == nil && g != nil {
		cfg.BrowserGrants = service
	}
	if cfg.DynamicPermissions == nil && d != nil {
		cfg.DynamicPermissions = service
	}
	return New(store, cfg)
}

type Store interface {
	followupPort
	eventPort
	identityPort
	conversationPort
	activityPort
	artifactPort
	audioPort
	goalPort
	taskPort
	appPort
	browserPort
	ideaPort
}
