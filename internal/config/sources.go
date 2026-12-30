package config

import (
	"maps"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Track presence, including explicit false, zero and empty settings. Looking
// at the filesystem again would describe a different generation after edits.
func markSources(dst map[string]string, node *yaml.Node, path, source string) {
	if path != "" {
		dst[path] = source
	}
	if node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if path != "" {
			key = path + "." + key
		}
		markSources(dst, node.Content[i+1], key, source)
	}
}

func (f FileConfig) settingSources(get func(string) string, overrides map[string]string, replaced map[string]bool) (map[string]string, map[string]string) {
	out := f.sources
	if out == nil {
		out = map[string]string{}
	}
	origin := func(key string) string {
		if _, ok := overrides[key]; ok {
			return "cli"
		}
		if _, ok := os.LookupEnv(key); ok {
			return "env"
		}
		return ""
	}
	for k, v := range configurationKeys {
		if src := origin(k); src != "" {
			out["settings."+v] = src
		}
	}
	for path := range out {
		if rest, ok := strings.CutPrefix(path, "model_providers."); ok {
			id, _, _ := strings.Cut(rest, ".")
			if replaced[id] {
				delete(out, path)
			}
		}
	}
	for _, section := range []string{"security", "roles", "model_providers", "secrets"} {
		k := "SPROUT_" + strings.ToUpper(section)
		if raw := get(k); raw != "" {
			var node yaml.Node
			if yaml.Unmarshal([]byte(raw), &node) == nil && len(node.Content) == 1 {
				markSources(out, node.Content[0], section, origin(k))
			}
		}
	}
	cli := map[string]string{}
	maps.Copy(cli, f.CLI)
	for _, name := range []string{"json", "no-start", "timeout"} {
		if v, ok := os.LookupEnv("SPROUT_CLI_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))); ok {
			out["cli."+name] = "env"
			cli[name] = v
		}
	}
	return out, cli
}

func (c Config) Source(path string) string {
	if s := c.Sources[path]; s != "" {
		return s
	}
	return "default"
}

func SettingNames() map[string]string { return maps.Clone(configurationKeys) }
