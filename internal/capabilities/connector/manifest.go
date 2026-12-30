package connector

import (
	"crypto/sha256"
	"fmt"
	"gopkg.in/yaml.v3"
	"io/fs"
)

// Manifest identifies an installed driver. The driver owns protocol-specific
// validation and secret substitution when the account is connected.
type Manifest struct {
	ID, Title, Description string
	Digest                 string `yaml:"-"`
}

func ParseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	if m.ID == "" || m.Title == "" {
		return m, fs.ErrInvalid
	}
	m.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	return m, nil
}
