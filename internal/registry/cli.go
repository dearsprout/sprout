package registry

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// CLI packages are selected as complete directories. Only the distribution
// and the private instance can supply executable definitions. The adapter
// reads each independently and rechecks the winning source before use.
func CLIConnectors(builtin, instance fs.FS) ([]string, error) {
	ids := map[string]bool{}
	for _, src := range []fs.FS{builtin, instance} {
		entries, err := fs.ReadDir(src, "connectors")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if (e.IsDir() || e.Type()&fs.ModeSymlink != 0) && !strings.HasPrefix(e.Name(), ".") {
				ids[e.Name()] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}
