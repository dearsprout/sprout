package registry

import (
	"errors"
	"io/fs"
	"strings"
)

// LoadSkins isolates failures at package granularity. The parser is supplied
// by bootstrap so the registry has no dependency on a product feature.
func LoadSkins[T any](builtin, instance, workspace fs.FS, parse func(root fs.FS, id, source string) (T, error), skip func(source, id string, err error)) map[string]T {
	result := map[string]T{}
	for _, level := range []Level{{"builtin", builtin}, {"instance", instance}, {"workspace", workspace}} {
		if level.FS == nil {
			continue
		}
		entries, err := fs.ReadDir(level.FS, ".")
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				skip(level.Name, "", err)
			}
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				skip(level.Name, name, fs.ErrInvalid)
				continue
			}
			if !entry.IsDir() {
				continue
			}
			item, err := parse(level.FS, name, level.Name)
			if err != nil {
				skip(level.Name, name, err)
				continue
			}
			result[name] = item
		}
	}
	return result
}
