package config

import (
	"encoding/json"
	"slices"

	"gopkg.in/yaml.v3"
)

type LocalSpeech struct {
	Previous   ModelSelection `yaml:"previous,omitempty"`
	Vocabulary []string       `yaml:"vocabulary,omitempty"`
}

// EditLocalSpeech replaces just the requested node, keeping unrelated
// settings, credentials and comments byte-for-byte intact.
func EditLocalSpeech(raw []byte, key string, value any) ([]byte, error) {
	d, err := parseModelDocument(raw)
	if err != nil || d.root.Kind != yaml.MappingNode || d.root.Anchor != "" || (key != "previous" && key != "vocabulary") {
		return nil, errModelFormat
	}
	b, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	item := key + ": " + string(b)
	section := field(d.root, "local_speech")
	if section == nil {
		return d.insert(d.root, []string{"local_speech: {" + item + "}"})
	}
	if section.Kind != yaml.MappingNode || !plainNode(section) {
		return nil, errModelFormat
	}
	node := field(section, key)
	if node == nil {
		return d.insert(section, []string{item})
	}
	end, err := d.end(node)
	if err != nil {
		return nil, err
	}
	return slices.Replace(slices.Clone(raw), d.pos(node), end, b...), nil
}
