package discovery

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/agent"
)

// LoadToolNamespace identifies the namespace discovery tool.
const LoadToolNamespace = "tool.load"

type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Schema struct {
	Namespace   string     `json:"namespace"`
	Description string     `json:"description"`
	Functions   []Function `json:"functions"`
}

type Envelope struct {
	Type string `json:"type"`
	Tool Schema `json:"tool"`
}

type Load []Envelope

func (loaded Load) Text() ([]byte, error) {
	raw, err := json.Marshal(loaded)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, group := range loaded {
		count += len(group.Tool.Functions)
	}
	return []byte(fmt.Sprintf("Loaded %d namespace(s) with %d function(s). Full schemas:\n%s", len(loaded), count, raw)), nil
}

// LoadedToolNamespaces reads a successful host receipt, not model-supplied args.
func LoadedToolNamespaces(receipt string) []string {
	header, body, ok := strings.Cut(receipt, "\n")
	if !ok || !strings.HasPrefix(header, "Loaded ") {
		return nil
	}
	var loaded Load
	if json.Unmarshal([]byte(body), &loaded) != nil {
		return nil
	}
	names := []string{}
	for _, group := range loaded {
		if group.Type != "tool" || group.Tool.Namespace == "" || len(group.Tool.Functions) == 0 {
			return nil
		}
		names = append(names, group.Tool.Namespace)
	}
	return names
}

func Discovered(namespace string, items []agent.Item) bool {
	for _, it := range items {
		if it.Role == "tool" && (it.LoadedNamespace == namespace ||
			it.TrustedInstruction && slices.Contains(LoadedToolNamespaces(it.Text()), namespace)) {
			return true
		}
	}
	return false
}
