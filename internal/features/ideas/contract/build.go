package contract

import (
	"bytes"
	"encoding/json"
)

// BuildSpec is private immutable card content, never an execution instruction.
// There are no provider or scheduling fields.
type BuildSpec struct {
	Version   int               `json:"version"`
	Kind      string            `json:"kind"`
	Materials map[string]string `json:"materials,omitempty"`
}

// Reject unsupported fields rather than accepting promises that cannot run.
func (b *BuildSpec) UnmarshalJSON(raw []byte) error {
	type wire BuildSpec
	var value wire
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*b = BuildSpec(value)
	return nil
}

type Capability struct {
	Kind       string `json:"kind"`
	Action     string `json:"action"`
	Available  bool   `json:"available"`
	Activation string `json:"activation"`
	Boundary   string `json:"boundary"`
}
