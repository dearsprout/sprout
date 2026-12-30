// Package catalog manages voice options, preferences and audio previews.
package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/features/identity"
	"io"
	"os"
	"path/filepath"
	"unicode"
	"unicode/utf8"
)

func readDocument(path string, limit int64, into any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("invalid appearance document")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return err
	}
	data = bytes.TrimSpace(data)
	if int64(len(data)) > limit || len(data) == 0 || data[0] != '{' || !utf8.Valid(data) || !json.Valid(data) {
		return errors.New("invalid appearance document")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

func writeDocument(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return identity.WriteAtomic(path, append(data, '\n'))
}

func validText(value string, limit int) bool {
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
