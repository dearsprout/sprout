package registry

import (
	"fmt"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"io/fs"
	"strings"
)

// ManagedSkills keeps publisher and installation provenance separate. A
// duplicate manifest name makes both sources unavailable. It never transfers
// the approval for the original package to its replacement.
func ManagedSkills(reader skill.ResourceReader, bundled, installed string) ([]skill.Skill, error) {
	return managedSkills(reader, bundled, installed, &[3]int{})
}

func managedSkills(reader skill.ResourceReader, bundled, installed string, loaded *[3]int) ([]skill.Skill, error) {
	items := map[string]skill.Skill{}
	for i, dir := range []string{bundled, installed} {
		if dir == "" {
			continue
		}
		root, closeRoot, err := reader.OpenRoot(dir, "")
		if err != nil {
			return nil, fmt.Errorf("open skills directory: %w", err)
		}
		err = readPackages(items, root, reader, dir, i == 0, &loaded[i])
		closeRoot()
		if err != nil {
			return nil, err
		}
	}
	for id, s := range items {
		if s.Amends != "" {
			items[id] = s.ResolveAmendment(items[s.Amends])
		}
	}
	return all(items), nil
}

func readPackages(items map[string]skill.Skill, root fs.FS, reader skill.ResourceReader, dir string, builtin bool, loaded *int) error {
	dirs, err := fs.ReadDir(root, ".")
	if err != nil {
		return fmt.Errorf("list skills: %w", err)
	}
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		s, ok := skill.ParseManaged(root, reader, dir, d.Name(), builtin)
		if !ok {
			continue
		}
		(*loaded)++
		if prev, exists := items[s.ID]; exists {
			s = s.Conflict(prev)
		}
		items[s.ID] = s
	}
	return nil
}
