package reset

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Files lists product-owned roots explicitly. Neither the installation root,
// shared workspace, connector packages, prompt overrides nor saved logins are
// reset. Root.RemoveAll removes symlinks rather than their targets.
type Files struct{ Home, Workspace, Instance string }

func homeContent() []string {
	return []string{"stickers", "work", "user/voice.json", "private/assistant-mailbox"}
}

// ValidateProtected rejects configurations that place installation files or the
// database inside a user-content root. Resolve existing aliases before comparing.
func (f Files) ValidateProtected(paths ...string) error {
	roots := []string{
		filepath.Join(f.Home, "assets/avatar"),
		filepath.Join(f.Workspace, f.Instance),
	}
	for _, name := range homeContent() {
		roots = append(roots, filepath.Join(f.Home, name))
	}
	resolve := func(p string) (string, error) {
		p, err := filepath.Abs(p)
		if err != nil {
			return "", err
		}
		// Resolve the longest existing prefix, also for not-yet-created files.
		var suffix string
		for {
			actual, err := filepath.EvalSymlinks(p)
			if err == nil {
				return filepath.Join(actual, suffix), nil
			}
			if !errors.Is(err, os.ErrNotExist) || filepath.Dir(p) == p {
				return "", err
			}
			suffix = filepath.Join(filepath.Base(p), suffix)
			p = filepath.Dir(p)
		}
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		protected, err := resolve(p)
		if err != nil {
			return err
		}
		for _, root := range roots {
			root, err := resolve(root)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(protected))
			if err != nil {
				return err
			}
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("reset content root overlaps protected installation or database path")
			}
		}
	}
	return nil
}

func (f Files) Erase(ctx context.Context) error {
	if f.Instance == "" || filepath.Base(f.Instance) != f.Instance || f.Instance == "." || f.Instance == ".." {
		return errors.New("invalid reset instance")
	}
	home, err := os.OpenRoot(f.Home)
	if err != nil {
		return err
	}
	defer home.Close()
	workspace, err := os.OpenRoot(f.Workspace)
	if err != nil {
		return err
	}
	defer workspace.Close()
	homePaths := homeContent()
	if err := safeParents(workspace, filepath.Join(f.Instance, "leaf")); err != nil {
		return err
	}
	for _, p := range append(append([]string{}, homePaths...), "assets/avatar/leaf") {
		if err := safeParents(home, p); err != nil {
			return err
		}
	}
	for _, p := range homePaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := home.RemoveAll(p); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := workspace.RemoveAll(f.Instance); err != nil {
		return err
	}
	// User avatars are flat, generated files. Keep bundled reference resources
	// and local reverse-engineering material in subdirectories untouched.
	avatars, err := home.OpenRoot("assets/avatar")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer avatars.Close()
	d, err := avatars.Open(".")
	if err != nil {
		return err
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := avatars.Remove(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// Reject even in-root aliases: an instance's directory must never alias a
// sibling instance or installation/configuration directory.
func safeParents(root *os.Root, name string) error {
	parts := strings.Split(filepath.ToSlash(filepath.Dir(name)), "/")
	current := ""
	for _, part := range parts {
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("reset path parent is not a real directory")
		}
	}
	return nil
}
