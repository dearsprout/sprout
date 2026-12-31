// Package config loads and validates instance parameters.
package config

import (
	localnet "github.com/dearsprout/sprout/internal/shared/network"

	"errors"
	"fmt"

	security "github.com/dearsprout/sprout/internal/security/review"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Config struct {
	Updates           Updates
	ExternalAccess    *ExternalAccess
	Runtimes          map[string]Runtime
	Roles             map[string]Role
	Secrets           map[string]string
	ConfigPath        string
	ConfigRevision    int64
	ModelOverride     bool
	ProviderOverrides map[string]bool
	Overrides         map[string]string
	Sources           map[string]string
	CLI               map[string]string

	Security         security.SecurityConfig
	Home             string
	CacheRoot        string
	InstanceID       string
	WorkspaceDir     string
	Listen           string
	Auth             string
	HTTPS            bool
	DatabasePath     string
	SkillsDir        string
	BrowserPath      string
	BrowserUserAgent string
	LocalSpeech      LocalSpeech
	Models           ModelConfiguration
	ModelProviders   map[string]ModelProvider
	Parameters       map[string]string
}

func LoadConfig() (Config, error) { return LoadConfigWithHome("") }

// LoadConfigWithHome applies a command-local override without mutating the environment.
func LoadConfigWithHome(home string) (Config, error) { return Loader{}.Load(home, "", nil) }
func (l Loader) Load(home, path string, overrides map[string]string) (Config, error) {
	entrySource := func(arg, key string) string {
		if arg != "" {
			return "cli"
		}
		if os.Getenv(key) != "" {
			return "env"
		}
		return "default"
	}
	homeSource, pathSource := entrySource(home, "SPROUT_HOME"), entrySource(path, "SPROUT_CONFIG")
	file, path, err := l.ReadConfigFile(home, path)
	if err != nil {
		return Config{}, err
	}
	get := func(key string) string {
		if v, ok := overrides[key]; ok {
			return v
		}
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return file.Settings[configurationKeys[key]]
	}
	for key := range overrides {
		if configurationKeys[key] == "" && key != "SPROUT_SECRETS" && key != "SPROUT_SECURITY" && key != "SPROUT_ROLES" && key != "SPROUT_MODEL_PROVIDERS" {
			return Config{}, fmt.Errorf("unknown configuration key %s", key)
		}
	}
	secrets := file.Secrets
	if raw := get("SPROUT_SECRETS"); raw != "" {
		if err := l.decodeConfig([]byte(raw), &secrets); err != nil {
			return Config{}, errors.New("invalid SPROUT_SECRETS mapping")
		}
	}
	validName := regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$")
	for id, value := range secrets {
		if !validName.MatchString(id) || strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n") {
			return Config{}, errors.New("invalid named secret")
		}
	}
	entries := file.Roles
	if entries == nil {
		entries = map[string]RoleConfig{}
	}
	providers := file.ModelProviders
	if raw := get("SPROUT_ROLES"); raw != "" {
		if err := l.overlayRoles(entries, raw); err != nil {
			return Config{}, err
		}
	}
	providerOverrides := map[string]bool{}
	if raw := get("SPROUT_MODEL_PROVIDERS"); raw != "" {
		var entries map[string]ModelProvider
		if err := l.decodeConfig([]byte(raw), &entries); err != nil {
			return Config{}, configError(err, "invalid SPROUT_MODEL_PROVIDERS mapping")
		}
		if providers == nil {
			providers = map[string]ModelProvider{}
		}
		for id, entry := range entries {
			providers[id] = entry
			providerOverrides[id] = true
		}
	}
	security := file.Security
	if raw := get("SPROUT_SECURITY"); raw != "" {
		if err := l.decodeConfig([]byte(raw), &security); err != nil {
			return Config{}, configError(err, "invalid SPROUT_SECURITY")
		}
	}
	home, err = DataHome(home)
	if err != nil {
		return Config{}, err
	}
	if file.ExternalAccess != nil {
		if err := file.ExternalAccess.validate(home); err != nil {
			return Config{}, err
		}
	}
	cacheRoot, workspaceDir, err := loadDirectoriesFrom(get)
	if err != nil {
		return Config{}, err
	}
	auth := strings.ToLower(strings.TrimSpace(get("SPROUT_AUTH")))
	if auth == "" {
		auth = "auto"
	}
	if auth != "auto" && auth != "required" && auth != "off" {
		return Config{}, errors.New("SPROUT_AUTH must be auto, required or off")
	}
	https := get("SPROUT_HTTPS")
	if https != "" && https != "true" && https != "false" {
		return Config{}, errors.New("SPROUT_HTTPS must be true or false")
	}
	listen := get("SPROUT_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:8780"
	}
	host, service, err := net.SplitHostPort(listen)
	if err != nil {
		return Config{}, errors.New("SPROUT_LISTEN must contain a host and port")
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	port, portErr := strconv.ParseUint(service, 10, 16)
	if !localnet.ListenIP(ip) || portErr != nil {
		return Config{}, errors.New("SPROUT_LISTEN must be a valid local IP address (or 0.0.0.0 / ::) and numeric port")
	}
	listen = net.JoinHostPort(ip.String(), strconv.FormatUint(port, 10))

	databasePath := strings.TrimSpace(get("SPROUT_DATABASE_PATH"))
	if databasePath == "" {
		databasePath = filepath.Join(home, "sprout.db")
	}
	if !filepath.IsAbs(databasePath) {
		return Config{}, errors.New("SPROUT_DATABASE_PATH must be an absolute local file path")
	}
	browserPath := strings.TrimSpace(get("SPROUT_BROWSER"))
	if browserPath != "" && browserPath != "auto" && browserPath != "disabled" && !filepath.IsAbs(browserPath) {
		return Config{}, errors.New("SPROUT_BROWSER must be auto, disabled or an absolute browser executable path")
	}
	if security.Approval.WebsiteDefaults.Preset != "standard" {
		return Config{}, errors.New("security.approval.website_defaults.preset must be standard")
	}
	browserUserAgent := get("SPROUT_BROWSER_USER_AGENT")

	for id, p := range providers {
		if err := p.validate(id); err != nil {
			return Config{}, err
		}
	}
	parameters := make(map[string]string, len(configurationKeys))
	for key := range configurationKeys {
		parameters[key] = get(key)
	}
	sources, cli := file.settingSources(get, overrides, providerOverrides)
	sources["settings.home"], sources["settings.config"] = homeSource, pathSource
	switch file.Updates.Mode {
	case "":
		file.Updates.Mode = "notify"
	case "off", "notify", "auto":
	default:
		return Config{}, errors.New("updates.mode must be off, notify or auto")
	}
	cfg := Config{
		Updates: file.Updates,
		Sources: sources, CLI: cli,
		ExternalAccess: file.ExternalAccess, Runtimes: file.Runtimes, LocalSpeech: file.LocalSpeech,
		Secrets: secrets, ConfigPath: path, ConfigRevision: file.revision, ModelOverride: get("SPROUT_ROLES") != "", Overrides: overrides, Security: security, ModelProviders: providers, ProviderOverrides: providerOverrides,
		Home: home, CacheRoot: cacheRoot, WorkspaceDir: workspaceDir, Listen: listen, Auth: auth, HTTPS: https == "true", DatabasePath: filepath.Clean(databasePath),
		SkillsDir: get("SPROUT_SKILLS_DIR"), BrowserPath: browserPath, BrowserUserAgent: browserUserAgent, Parameters: parameters,
	}
	if err := cfg.resolveSelections(entries); err != nil {
		return Config{}, err
	}
	cfg.InstanceID, err = cfg.ReadInstanceID()
	return cfg, err
}

// DirectAuthEnabled reports whether direct connections to the listener require
// access-token authentication. Under the default "auto" policy, every
// non-loopback listener requires authentication while loopback stays open.
func (c Config) DirectAuthEnabled() bool {
	switch c.Auth {
	case "off":
		return false
	case "required":
		return true
	default:
		return !localnet.IsLoopbackListen(c.Listen)
	}
}
