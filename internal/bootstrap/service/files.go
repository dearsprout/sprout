package service

import (
	"errors"
	"os"
	"path/filepath"
)

// First creation must never replace another process's key or token. Rotation
// replaces only a previously validated digest, never the signing key.
func PublishCredential(path string, data []byte, replace bool) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".access-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(data)
	if err := errors.Join(writeErr, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	if replace {
		return os.Rename(temp.Name(), path)
	}
	return os.Link(temp.Name(), path)
}
