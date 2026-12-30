package agent

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// Def is an untrusted data definition. Its host supplies a strict format decoder
// and resolves the selected model and all executable policy.
type Def struct {
	ID                string
	Amends            string
	Enabled           *bool
	Description       string
	ModelRole         string `yaml:"model_role"`
	Prompts           []string
	Tools             []string
	RequiredToolFlags map[string]string `json:",omitempty" yaml:"-"`
	Resources         []string          `yaml:"-"`
	Context           ContextPolicy
	Budget            Budget
}

func ParseDef(id string, data []byte, base Def, decode func([]byte, any) error) (Def, error) {
	header, ok := strings.CutPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "---\n")
	raw, body, end := strings.Cut(header+"\n", "\n---\n")
	if !ok || !end {
		return Def{}, fs.ErrInvalid
	}
	var a Def
	var headerFields map[string]any
	if err := decode([]byte(raw), &headerFields); err != nil {
		return Def{}, err
	}
	if amend, ok := headerFields["amends"]; ok {
		if base.ID == "" || amend != base.ID || base.ID != id {
			return Def{}, fs.ErrInvalid
		}
		a = base
	}

	if err := decode([]byte(raw), &a); err != nil {
		return Def{}, err
	}
	if a.ID == "" {
		a.ID = id
	}
	if a.ID != id || a.ModelRole == "" {
		return Def{}, fs.ErrInvalid
	}
	if a.Description == "" {
		a.Description = strings.TrimSpace(body)
	}
	return a, nil
}

func (a *Agent) Validate() error {
	if a == nil || a.ID == "" || a.Model.Ref == "" || a.Budget.MaxSteps < 1 || a.Budget.MaxToolCalls < 0 || a.Budget.MaxRetries < 0 || a.Context.CompactAt < 0 || a.Context.CompactAt > 1 || a.Context.KeepRecent < 0 {
		return errors.New("invalid agent definition")
	}
	if a.Output != nil && len(a.Output.Schema) > 0 && !json.Valid(a.Output.Schema) {
		return errors.New("invalid output schema")
	}
	return nil
}
func (a *Agent) Digest() string {
	var schema json.RawMessage
	if a.Output != nil {
		schema = a.Output.Schema
	}
	data, _ := json.Marshal([]any{a.ID, a.Description, a.Model, a.Prompts, a.Tools, a.Context, a.Budget, schema, len(a.Hooks), len(a.Dynamic), len(a.Authorize), len(a.Compact), len(a.ReviewInput), len(a.ReviewOutput)})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
