// Package auth implements private credential files and sign-in attempts.
package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// Account is shared by the catalog and its driver. Mu protects the file,
// active sign-in and writes that must still belong to a particular revision.
type Account struct {
	Mu   sync.Mutex
	File File
}

// File is the on-disk credential codec. Connector accounts hold Account.Mu
// while accessing it. Assistant mail stages independent files by account key.
type File string

type Credential struct {
	Secret, Revision        string
	NeedsReauth             bool
	Variant, Address, AppID string
	Session                 map[string][]byte
}

func (path File) Load() (Credential, error) {
	var v Credential
	info, err := os.Lstat(string(path))
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 2<<20 {
		return v, cc.ErrUnavailable
	}
	data, err := os.ReadFile(string(path))
	if err != nil || json.Unmarshal(data, &v) != nil || v.Secret == "" || v.Revision == "" {
		return Credential{}, cc.ErrUnavailable
	}
	return v, nil
}

func (path File) Save(v Credential) error {
	dir := filepath.Dir(string(path))
	if os.MkdirAll(dir, 0700) != nil {
		return cc.ErrUnavailable
	}
	f, err := os.CreateTemp(dir, ".credential-*")
	if err != nil {
		return cc.ErrUnavailable
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if f.Close() != nil || err != nil || os.Rename(f.Name(), string(path)) != nil {
		return cc.ErrUnavailable
	}
	return nil
}

type Rejected string

func (r Rejected) Error() string { return string(r) }
func (r Rejected) Unwrap() error { return cc.ErrCredentialRejected }
