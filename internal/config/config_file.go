package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	security "github.com/dearsprout/sprout/internal/security/review"
	"gopkg.in/yaml.v3"
)

const Version = 1
const InitialConfig = "version: 1\nsettings: {}\n"

type versionError string

func (e versionError) Error() string { return string(e) }

type Updates struct {
	Mode string `yaml:"mode"`
}
type FileConfig struct {
	Updates        Updates               `yaml:"updates,omitempty"`
	Version        int                   `yaml:"version"`
	ExternalAccess *ExternalAccess       `yaml:"external_access,omitempty"`
	LocalSpeech    LocalSpeech           `yaml:"local_speech,omitempty"`
	Runtimes       map[string]Runtime    `yaml:"runtimes,omitempty"`
	Roles          map[string]RoleConfig `yaml:"roles,omitempty"`
	revision       int64
	sources        map[string]string
	Secrets        map[string]string `yaml:"secrets"`

	ModelProviders map[string]ModelProvider     `yaml:"model_providers"`
	Commands       map[string]map[string]string `yaml:"commands"`
	Settings       map[string]string            `yaml:"settings"`
	CLI            map[string]string            `yaml:"cli"`
	Security       security.SecurityConfig      `yaml:"security"`
}

// The composition root supplies the vendor catalog. Check the field before
// decoding its contents so even malformed declarations get a safe diagnostic.
type Loader struct {
	IsPreset func(baseURL string) bool
}

type presetModelsError struct{ id string }

func (e *presetModelsError) Error() string {
	return "model_providers." + e.id + ".models: 预置提供商使用内置模型目录，请删除此字段并在 roles 中选择岗位模型"
}

func (l Loader) decodeConfig(raw []byte, target any) error {
	// Reject null/alias values so an explicit setting cannot silently disappear
	// or inherit a different switch through an implicit YAML merge.
	var document yaml.Node
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return errors.New("configuration must be a mapping")
	}
	if f, ok := target.(*FileConfig); ok {
		v := field(document.Content[0], "version")
		if v == nil {
			return versionError("配置缺少 version，请先转换配置")
		}
		var version int
		if v.Tag != "!!int" || v.Decode(&version) != nil {
			return versionError("配置 version 必须为整数")
		}
		if version < Version {
			return versionError("配置 version 过低，请先转换配置")
		}
		if version > Version {
			return versionError("配置 version 过高，请更新 Sprout")
		}
		f.sources = make(map[string]string)
		markSources(f.sources, document.Content[0], "", "file")
		if err := validateRouteFields(document.Content[0]); err != nil {
			return err
		}
	}
	if l.IsPreset != nil {
		var providers *yaml.Node
		switch target.(type) {
		case *FileConfig:
			providers = field(document.Content[0], "model_providers")
		case *map[string]ModelProvider:
			providers = document.Content[0]
		}
		if providers != nil && providers.Kind == yaml.MappingNode {
			for i := 0; i < len(providers.Content); i += 2 {
				id, p := providers.Content[i].Value, providers.Content[i+1]
				base := field(p, "base_url")
				if modelProviderID.MatchString(id) && base != nil && field(p, "models") != nil && l.IsPreset(base.Value) {
					return &presetModelsError{id}
				}
			}
		}
	}
	if err := validateConfigNode(document.Content[0]); err != nil {
		return err
	}

	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(target); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("trailing configuration value")
	}
	return nil
}
func validateConfigNode(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Tag == "!!null" || n.Tag == "!!merge" {
		return errors.New("null, aliases and merge keys are not configuration values")
	}
	for _, child := range n.Content {
		if err := validateConfigNode(child); err != nil {
			return err
		}
	}
	return nil
}

// Only surface validation errors that do not include private configuration values.
func configError(err error, fallback string) error {
	var ver versionError
	if errors.As(err, &ver) {
		return ver
	}
	var route routeFieldError
	if errors.As(err, &route) {
		return route
	}
	var preset *presetModelsError
	if errors.As(err, &preset) {
		return preset
	}
	return errors.New(fallback)
}

func (l Loader) ReadConfigFile(home, path string) (FileConfig, string, error) {
	cfg := FileConfig{Security: security.DefaultSecurityConfig()}
	explicit := path != ""
	if path == "" {
		path = os.Getenv("SPROUT_CONFIG")
		explicit = path != ""
	}
	if path == "" {
		var err error
		home, err = DataHome(home)
		if err != nil {
			return cfg, "", err
		}
		path = filepath.Join(home, "config.yaml")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return cfg, "", err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return cfg, path, nil
	}
	if err != nil {
		return cfg, path, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return cfg, path, errors.New("config must be a private regular file (0600), at most 1 MiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, path, err
	}
	cfg.revision = FileRevision(raw)
	if err = l.decodeConfig(raw, &cfg); err != nil {
		return cfg, path, configError(err, "invalid configuration YAML, duplicate key, or unknown field")
	}
	for key := range cfg.Settings {
		if !validFileSetting(key) {
			return cfg, path, fmt.Errorf("unknown settings key %s", key)
		}
	}
	for key := range cfg.CLI {
		switch key {
		case "json", "timeout", "no-start":
		default:
			return cfg, path, fmt.Errorf("unknown global CLI setting %s", key)
		}
	}
	return cfg, path, nil
}
