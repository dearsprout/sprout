// Package http serves the local HTTP API and the embedded web application.
package http

import (
	"context"
	"errors"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	browser "github.com/dearsprout/sprout/internal/features/browser/api"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	connectorsapi "github.com/dearsprout/sprout/internal/features/connectors/api"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	permissionsapi "github.com/dearsprout/sprout/internal/features/permissions/api"
	skills "github.com/dearsprout/sprout/internal/features/skills/api"
	skinsapi "github.com/dearsprout/sprout/internal/features/skins/api"
	stickersapi "github.com/dearsprout/sprout/internal/features/stickers/api"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	updates "github.com/dearsprout/sprout/internal/features/updates/contract"
	"github.com/dearsprout/sprout/internal/features/voice/catalog"
	voiceapi "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	workspacefs "github.com/dearsprout/sprout/internal/features/workspace/api"
	localnet "github.com/dearsprout/sprout/internal/shared/network"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	channel "github.com/dearsprout/sprout/internal/transport/channels"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type Config struct {
	Updates            updates.Service
	Version            string
	Incoming           voiceapi.IncomingAPI
	Mailbox            mb.API
	Permissions        permissionsapi.PermissionService
	BrowserGrants      permissionsapi.BrowserGrantService
	DynamicPermissions permissionsapi.DynamicPermissionService
	ExecAvailable      bool
	Speech             SpeechProvider
	ASR                Transcriber
	ASRChoice          func() ASRSelection
	WorkspaceFS        workspacefs.Service
	ListenAddress      string
	Identity           identity.DocumentService
	AvatarAssets       identity.MediaService
	Voices             catalog.VoiceService
	Voice              VoiceCalls
	Browser            browser.Windows
	Connectors         connectorsapi.ConnectorCatalog
	Channels           *channel.Catalog
	Models             []string
	ModelSettings      modelsettings.SettingsService
	ModelImageInput    func(string) bool
	Skills             skills.Directory
	Skins              skinsapi.Directory
	Stickers           stickersapi.Library
	Assets             fs.FS
	Logger             *slog.Logger
	ImageGeneration    func() bool
	VideoGeneration    func() bool
	ArtifactPDF        DocumentExporter
	AppPreviews        AppPreviews
	FeedWire           feed.WireService
	FeedTopicPlan      func(context.Context, []string) error
	Notifications      bool
	WebPushPublicKey   string
}

type eventSource interface{ EventChanges() <-chan struct{} }

type httpCore struct {
	source  eventSource
	logger  *slog.Logger
	streams chan struct{}
}

func optional[T any](source any) T { v, _ := source.(T); return v }

// New assembles the mandatory ports. Optional services are bound only by
// the modules that expose them. No handler receives the full dependency set.
func New(store interface {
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
}, cfg Config) http.Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	skillCatalog := cfg.Skills
	if skillCatalog == nil {
		skillCatalog = skills.Empty()
	}
	channelCatalog := cfg.Channels
	if channelCatalog == nil {
		channelCatalog = &channel.Catalog{}
	}
	core := &httpCore{source: optional[eventSource](store), logger: logger, streams: make(chan struct{}, 64)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			Name  string `json:"name"`
			Ready bool   `json:"ready"`
		}{"sprout", true})
	})
	mux.HandleFunc("GET /api/v1/server", serverInfoHandler(cfg.Version))
	registerUpdates(mux, cfg.Updates)
	modelsModule := &modelRoutes{httpCore: core, modelSettings: cfg.ModelSettings, models: cfg.Models}
	modelsModule.register(mux)
	(&channelRoutes{httpCore: core, channels: channelCatalog}).register(mux)
	core.registerUserTimeZone(mux, optional[userTimeZoneStore](store))
	(&skillRoutes{httpCore: core, skills: skillCatalog}).register(mux)
	(&followupRoutes{httpCore: core, store: store}).register(mux)
	(&eventRoutes{httpCore: core, store: store, textModels: modelsModule.textModels}).register(mux)
	deviceModule := &deviceRoutes{
		httpCore:             core,
		iosAlarmStore:        optional[iosAlarmStore](store),
		iosNotificationStore: optional[iosNotificationStore](store),
		webPushStore:         optional[webPushStore](store),
	}
	deviceModule.register(mux, cfg.Notifications, cfg.WebPushPublicKey)
	identityModule := &identityRoutes{
		httpCore:    core,
		store:       store,
		artifactPDF: cfg.ArtifactPDF,
		avatarMedia: cfg.AvatarAssets,
		identity:    cfg.Identity,
	}
	identityModule.register(mux)
	registerMailbox(mux, cfg.Mailbox)
	(&stickerRoutes{httpCore: core, service: cfg.Stickers}).register(mux)
	(&skinRoutes{httpCore: core, service: cfg.Skins}).register(mux)
	conversationModule := &conversationRoutes{
		httpCore:            core,
		store:               store,
		identity:            cfg.Identity,
		messageInstallation: deviceModule.messageInstallation,
		modelRequest:        modelsModule.modelRequest,
		workspaceFS:         cfg.WorkspaceFS,
	}
	conversationModule.register(mux)
	activityModule := &activityRoutes{
		incoming: cfg.Incoming,
		httpCore: core,
		store:    store,
	}
	activityModule.register(mux)
	workspaceModule := &workspaceRoutes{
		httpCore:    core,
		artifactPDF: cfg.ArtifactPDF,
		fsSlots:     make(chan struct{}, 4),
		workspaceFS: cfg.WorkspaceFS,
	}
	workspaceModule.register(mux)
	artifactModule := &artifactRoutes{
		httpCore:        core,
		store:           store,
		artifactPDF:     cfg.ArtifactPDF,
		imageGeneration: cfg.ImageGeneration,
		modelImageInput: cfg.ModelImageInput,
		textModels:      modelsModule.textModels,
		videoGeneration: cfg.VideoGeneration,
	}
	artifactModule.register(mux)
	audioModule := &audioRoutes{
		incoming:            cfg.Incoming,
		httpCore:            core,
		store:               store,
		messageInstallation: deviceModule.messageInstallation,
		modelSettings:       cfg.ModelSettings,
		voices:              cfg.Voices,
	}
	audioModule.register(mux, cfg.Voice, cfg.Speech, cfg.ASR, cfg.ASRChoice)
	(&goalRoutes{httpCore: core, store: store}).register(mux)
	(&taskRoutes{httpCore: core, store: store, execAvailable: cfg.ExecAvailable}).register(mux)
	appModule := &appRoutes{
		httpCore:    core,
		store:       store,
		appPreviews: cfg.AppPreviews,
		writeApps:   conversationModule.writeApps,
	}
	appModule.register(mux)
	connectorModule := &connectorRoutes{
		httpCore:      core,
		iosAlarmStore: optional[iosAlarmStore](store),
		connectors:    cfg.Connectors,
	}
	connectorModule.register(mux)
	deviceModule.connectorUpdates = connectorModule.connectorUpdates
	permissionsModule := &permissionsRoutes{
		httpCore:           core,
		browserGrants:      cfg.BrowserGrants,
		connectors:         cfg.Connectors,
		dynamicPermissions: cfg.DynamicPermissions,
		execAvailable:      cfg.ExecAvailable,
		permissions:        cfg.Permissions,
	}
	permissionsModule.register(mux)
	browserModule := &browserRoutes{
		httpCore: core,
		store:    store,
		browser:  cfg.Browser,
	}
	browserModule.register(mux)
	ideaModule := &ideaRoutes{
		httpCore:     core,
		store:        store,
		writeSession: conversationModule.writeSession,
	}
	ideaModule.register(mux)
	feedModule := &feedRoutes{
		httpCore:          core,
		feedStore:         optional[feedStore](store),
		feedWireJobStore:  optional[feedWireJobStore](store),
		feedWirePostStore: optional[feedWirePostStore](store),
		feedImageStore:    optional[feedImageStore](store),
		feedTopicPlan:     cfg.FeedTopicPlan,
		feedWire:          cfg.FeedWire,
		modelRequest:      modelsModule.modelRequest,
		textModels:        modelsModule.textModels,
	}
	feedModule.register(mux)
	var static http.Handler = http.NotFoundHandler()
	if cfg.Assets != nil {
		static = assetsHandler(cfg.Assets)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; object-src 'none'; base-uri 'none'")
		if !allowedRequestHost(r, cfg.ListenAddress) {
			writeError(w, http.StatusForbidden, "unexpected request host")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if !sameOrigin(r) {
				writeError(w, http.StatusForbidden, "expected a same-origin request")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			mux.ServeHTTP(&apiWriter{ResponseWriter: w}, r)
			return
		}
		static.ServeHTTP(w, r)
	})
}

func allowedHost(host, listen string, secure bool) bool {
	addr, port, err := net.SplitHostPort(listen)
	if err == nil {
		ip := net.ParseIP(addr)
		if ip != nil && !ip.IsLoopback() {
			if !localnet.ListenIP(ip) {
				return false
			}
			if ip.IsUnspecified() {
				return wildcardHost(host, port, secure, ip.To4() != nil)
			}
			// Exact host validation prevents arbitrary host names from reaching a non-loopback listener.
			if host == listen {
				return true
			}
			return (secure && port == "443" || !secure && port == "80") && host == strings.TrimSuffix(listen, ":"+port)
		}
	}
	return loopbackHost(host)
}

func wildcardHost(host, port string, secure, ipv4Only bool) bool {
	reqHost, reqPort, err := net.SplitHostPort(host)
	if err != nil {
		reqHost = host
		if strings.HasPrefix(reqHost, "[") && strings.HasSuffix(reqHost, "]") {
			reqHost = reqHost[1 : len(reqHost)-1]
		}
		if secure {
			reqPort = "443"
		} else {
			reqPort = "80"
		}
	}
	if reqPort != port {
		return false
	}
	if strings.EqualFold(reqHost, "localhost") {
		return true
	}
	ip := net.ParseIP(reqHost)
	if ip == nil {
		return false
	}
	if ipv4Only && ip.To4() == nil {
		return false
	}
	return localnet.IsLocalInterfaceIP(ip)
}

func loopbackHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sameOrigin(r *http.Request) bool {
	if origin := verifiedOrigin(r); origin != "" {
		if values := r.Header.Values("Origin"); len(values) != 0 && (len(values) != 1 || values[0] != origin) {
			return false
		}
		if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) != 0 {
			if len(sites) != 1 {
				return false
			}
			if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == accessPath {
				return sites[0] == "same-origin" || sites[0] == "none"
			}
			return sites[0] != "cross-site" || initialPage(r)
		}
		return true
	}
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 1 || len(sites) == 1 && sites[0] == "cross-site" {
		return false
	}
	if len(r.Header.Values("Origin")) == 0 {
		return true
	}
	origin, ok := singleHeader(r, "Origin")
	u, err := url.Parse(origin)
	if !ok || err != nil || u.User != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return u.Scheme == scheme && strings.EqualFold(u.Host, r.Host)
}

func assetsHandler(assets fs.FS) http.Handler {
	h := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			writeError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		h.ServeHTTP(w, r)
	})
}

func (a *httpCore) fail(w http.ResponseWriter, r *http.Request, err error) {
	var uploads *artifactsdata.MissingUploads
	switch {
	case errors.Is(err, artifactsdata.ErrFileMissing):
		writeJSON(w, http.StatusNotFound, HTTPError{Code: "artifact_file_missing", Error: errorText("artifact_file_missing")})
	case errors.As(err, &uploads):
		writeJSON(w, http.StatusNotFound, HTTPError{Code: "upload_not_found", Error: errorText("upload_not_found"), UploadIDs: uploads.IDs})
	case errors.Is(err, workdata.ErrUnknownModel):
		writeError(w, 400, "model_not_found")
	case errors.Is(err, recorderr.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, feeddata.ErrGenerationPaused):
		writeError(w, http.StatusServiceUnavailable, "feed_generation_paused")
	case errors.Is(err, workdata.ErrModelUnavailable):
		writeError(w, http.StatusServiceUnavailable, "model_unavailable")
	case errors.Is(err, stickerdata.ErrNotFound):
		writeError(w, http.StatusNotFound, stickerdata.ErrNotFound.Error())
	case errors.Is(err, chatdata.ErrReplySourceNotFound):
		writeError(w, http.StatusNotFound, chatdata.ErrReplySourceNotFound.Error())
	case errors.Is(err, chatdata.ErrGoalReferenceNotFound):
		writeError(w, http.StatusNotFound, chatdata.ErrGoalReferenceNotFound.Error())
	case errors.Is(err, recorderr.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, recorderr.ErrConflict):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "request timed out")
	default:
		a.logger.ErrorContext(r.Context(), "request failed", "method", r.Method, "route", r.Pattern, "client", clientBuild(r), telemetry.FailureAt("http.request", err))
		writeError(w, http.StatusInternalServerError, "internal_error")
	}
}
