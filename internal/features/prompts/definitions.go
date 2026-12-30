package prompts

import (
	"encoding/json"
	"errors"
	runtimeprompt "github.com/dearsprout/sprout/internal/runtime/prompt"
	"slices"
)

func (s Snapshot) Bind(defs json.RawMessage) Snapshot {
	if len(defs) > 0 {
		s.definitions = slices.Clone(defs)
		s.revision = sum(append([]byte(s.revision), defs...))
	}
	return s
}
func (s Snapshot) Definitions() json.RawMessage { return slices.Clone(s.definitions) }
func (s Snapshot) Blocks() []runtimeprompt.Block {
	rows := s.List()
	out := make([]runtimeprompt.Block, 0, len(rows))
	for _, r := range rows {
		out = append(out, runtimeprompt.Block{ID: r.ID, Source: r.Source, Body: s.values[r.ID], Digest: r.SHA256})
	}
	return out
}
func FromBlocks(blocks []runtimeprompt.Block) (Snapshot, error) {
	v, sources := map[string]string{}, map[string]string{}
	defaults := Defaults()
	for _, b := range blocks {
		if base, ok := defaults.values[b.ID]; ok && base != b.Body {
			if err := validate(b.ID, b.Body, base); err != nil {
				return Snapshot{}, err
			}
		}
		v[b.ID], sources[b.ID] = b.Body, b.Source
	}
	for id := range defaults.values {
		if v[id] == "" {
			return Snapshot{}, errors.New("missing built-in prompt " + id)
		}
	}
	return makeSnapshot(v, sources), nil
}
