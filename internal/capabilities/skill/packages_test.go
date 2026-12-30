package skill

import (
	"io/fs"
	"maps"
	"slices"
)

func fixturePackages(reader ResourceReader, bundled, installed string) ([]Skill, error) {
	items := map[string]Skill{}
	for i, dir := range []string{bundled, installed} {
		if dir == "" {
			continue
		}
		root, closeRoot, err := reader.OpenRoot(dir, "")
		if err != nil {
			return nil, err
		}
		defer closeRoot()
		entries, err := fs.ReadDir(root, ".")
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			s, ok := ParseManaged(root, reader, dir, entry.Name(), i == 0)
			if !ok {
				continue
			}
			if previous, exists := items[s.ID]; exists {
				s = s.Conflict(previous)
			}
			items[s.ID] = s
		}
	}
	var result []Skill
	for _, id := range slices.Sorted(maps.Keys(items)) {
		s := items[id]
		result = append(result, s.ResolveAmendment(items[s.Amends]))
	}
	return result, nil
}
