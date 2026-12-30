package registry

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"time"
)

// Only walk definition roots. The workspace may also contain unrelated
// private directories. Preserve the same confined file systems as the loader.
type tree struct {
	root fs.FS
	dir  string
}

func (s Sources) trees() []tree {
	roots := levelTrees([]Level{{"instance", s.Instance}, {"workspace", s.Workspace}})
	for _, root := range []fs.FS{s.Overrides, s.InstalledFiles} {
		if root != nil {
			roots = append(roots, tree{root, "."})
		}
	}
	return roots
}

func levelTrees(levels []Level) []tree {
	var roots []tree
	for _, l := range levels {
		if l.Name == "builtin" {
			continue
		}
		for _, dir := range definitionDirs {
			if l.Name == "instance" && dir == "connectors" {
				continue
			}
			roots = append(roots, tree{l.FS, dir})
		}
	}
	return roots
}

func SkinChanges(instance, workspace fs.FS) func() bool {
	return changes([]tree{{instance, "."}, {workspace, "."}})
}

// A failed stat must not suppress a load. Re-read periodically even if an
// editor restored size and timestamps in place. Each watcher owns its probe.
func changes(roots []tree) func() bool {
	var previous [32]byte
	var full time.Time
	return func() bool {
		h := sha256.New()
		for i, root := range roots {
			err := fs.WalkDir(root.root, root.dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					if path == root.dir && errors.Is(err, fs.ErrNotExist) {
						return nil
					}
					return err
				}
				info, err := d.Info()
				if err != nil {
					return err
				}
				var inode uint64
				if st, ok := info.Sys().(*syscall.Stat_t); ok {
					inode = uint64(st.Ino)
				}
				fmt.Fprintf(h, "%d %q %d %d %d %d\n", i, path, info.Mode(), info.Size(), info.ModTime().UnixNano(), inode)
				return nil
			})
			if err != nil {
				full = time.Time{}
				return true
			}
		}
		stamp := [32]byte(h.Sum(nil))
		if stamp == previous && time.Since(full) < time.Minute {
			return false
		}
		previous, full = stamp, time.Now()
		return true
	}
}
