package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/chromium"
	"github.com/dearsprout/sprout/internal/adapters/connector"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	outbound "github.com/dearsprout/sprout/internal/adapters/network"
	notifications "github.com/dearsprout/sprout/internal/adapters/notification"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	settings "github.com/dearsprout/sprout/internal/config"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
)

// Options is the assembled driver configuration, owned by the composition root.
type Options struct {
	Capabilities *inference.Capabilities
	Maintenance  *update.Control
	settings.Config
	Network         outbound.Config
	Route           *outbound.Route
	FeedSystem      feeddata.SystemConfiguration
	Model           inference.Config
	Images          inference.ImageConfig
	Videos          inference.VideoConfig
	APNS            notifications.APNSConfig
	WebPush         notifications.WebPushConfig
	Synthesis       *speech.SynthesisClient
	TextProviders   map[string]inference.Config
	ReviewProviders map[string]string
	Connectors      connector.Settings
	ConnectorSync   []connector.SyncTarget
}

func Loader() settings.Loader { return settings.Loader{IsPreset: modelsettings.IsPreset} }

func Load(home, path string, overrides map[string]string) (Options, error) {
	data, err := Loader().Load(home, path, overrides)
	if err != nil {
		return Options{}, err
	}
	get := func(key string) string { return data.Parameters[key] }
	browserUserAgent := data.BrowserUserAgent
	if err := chromium.ValidateUserAgent(browserUserAgent); err != nil {
		return Options{}, fmt.Errorf("SPROUT_BROWSER_USER_AGENT: %w", err)
	}
	networkConfig := outbound.Config{Mode: strings.TrimSpace(get("SPROUT_NETWORK_MODE")), ProxyURL: strings.TrimSpace(get("SPROUT_NETWORK_PROXY")), DNS: strings.TrimSpace(get("SPROUT_NETWORK_DNS"))}
	route, err := outbound.New(networkConfig)
	if err != nil {
		return Options{}, err
	}
	connectorSync, err := connector.ParseSyncTargets(get("SPROUT_CONNECTOR_SYNC_ACCOUNTS"))
	if err != nil {
		return Options{}, err
	}
	var feedSystem feeddata.SystemConfiguration
	if raw := strings.TrimSpace(get("SPROUT_FEED_SYSTEM")); raw != "" {
		object := map[string]json.RawMessage{}
		if json.Unmarshal([]byte(raw), &object) != nil || object == nil {
			return Options{}, errors.New("invalid SPROUT_FEED_SYSTEM: expected a JSON object")
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&feedSystem); err != nil || feedSystem.Validate() != nil {
			return Options{}, errors.New("invalid SPROUT_FEED_SYSTEM policy, anchor or controls")
		}
	}
	feedSystem = feedSystem.WithDefaults()
	cfg := Options{
		Config: data, Capabilities: inference.LoadCapabilities(data.Home),
		Network: networkConfig, Route: route,
		FeedSystem:    feedSystem,
		ConnectorSync: connectorSync,
		Connectors: connector.Settings{
			Directory:             strings.TrimSpace(get("SPROUT_CONNECTORS_DIR")),
			Origin:                strings.TrimSpace(get("SPROUT_CONNECTORS_ORIGIN")),
			Token:                 get("SPROUT_CONNECTORS_TOKEN"),
			AppID:                 strings.TrimSpace(get("SPROUT_CONNECTORS_APP_ID")),
			Executor:              strings.TrimSpace(get("SPROUT_CONNECTORS_EXECUTOR")),
			ResponseGuardExecutor: strings.TrimSpace(get("SPROUT_CONNECTORS_RESPONSE_GUARD_EXECUTOR")),
			DataClassAdapters:     get("SPROUT_CONNECTORS_DATA_CLASS_ADAPTERS"),
			SentinelOrigin:        strings.TrimSpace(get("SPROUT_SENTINEL_ORIGIN")),
			SentinelToken:         get("SPROUT_SENTINEL_TOKEN"),
		},
		WebPush: notifications.WebPushConfig{PrivateKey: get("SPROUT_WEB_PUSH_VAPID_PRIVATE_KEY"), Subject: strings.TrimSpace(get("SPROUT_WEB_PUSH_VAPID_SUBJECT"))},
		APNS: notifications.APNSConfig{
			TeamID:      strings.TrimSpace(get("SPROUT_APNS_TEAM_ID")),
			KeyID:       strings.TrimSpace(get("SPROUT_APNS_KEY_ID")),
			KeyFile:     strings.TrimSpace(get("SPROUT_APNS_KEY_FILE")),
			Topic:       strings.TrimSpace(get("SPROUT_APNS_TOPIC")),
			Environment: strings.TrimSpace(get("SPROUT_APNS_ENVIRONMENT")),
		},
	}
	if err := cfg.resolveModelProviders(); err != nil {
		return Options{}, err
	}
	return cfg, nil
}

// Publish a complete, editable mapping without replacing an existing file,
// including one concurrently created between configuration loading and Run.
func InitializeConfig(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".defaults-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(settings.InitialConfig)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Link(f.Name(), path); os.IsExist(err) {
		return nil
	}
	return err
}

func (cfg Options) UpdateOptions() update.Options {
	return update.Options{Config: cfg.Config, Route: cfg.Route, CheckToken: func() error {
		path, err := cfg.accessPath()
		if err != nil {
			return err
		}
		_, err = readAccessDigest(path)
		return err
	}}
}
