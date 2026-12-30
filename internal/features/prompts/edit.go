package prompts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
)

// Export materializes one default for editing. It never overwrites user files
// or activates an override. No files are created by ordinary server startup.
func Export(dir, id string) error {
	base, ok := Defaults().values[id]
	if !validID(id) || !ok {
		return fmt.Errorf("unknown prompt id: %s", id)
	}
	if !filepath.IsAbs(dir) {
		return errors.New("prompt override directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	unlock, err := lockEdit(root)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := readManifest(root, true)
	if err != nil {
		return err
	}
	for _, entry := range m.Files {
		if entry.ID == id {
			return fmt.Errorf("prompt already exported: %s", id)
		}
	}
	if err = root.MkdirAll(path.Dir(id), 0700); err != nil {
		return err
	}
	file, err := root.OpenFile(id+".md", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(base)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	m.Files = append(m.Files, File{id, sum([]byte(base)), sum([]byte(base))})
	return writeJSON(root, "manifest.json", m)
}

func readManifest(root *os.Root, allowAbsent bool) (Manifest, error) {
	raw, err := read(root, "manifest.json", 1<<20)
	if allowAbsent && errors.Is(err, os.ErrNotExist) {
		return Manifest{Version: 1, Files: []File{}}, nil
	}
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err = decodeJSON(raw, &m); err != nil {
		return m, err
	}
	if m.Version != 1 {
		return m, errors.New("unsupported draft prompt version")
	}
	return m, nil
}

func prepare(root *os.Root) (Snapshot, Manifest, activation, error) {
	return prepareExcept(root, nil)
}

func prepareExcept(root *os.Root, omit map[string]bool) (Snapshot, Manifest, activation, error) {
	base := Defaults()
	m, err := readManifest(root, false)
	a := activation{Version: 1, Files: map[string]override{}}
	if err != nil {
		return Snapshot{}, m, a, err
	}
	for i, entry := range m.Files {
		if omit[entry.ID] {
			continue
		}
		builtin, ok := base.values[entry.ID]
		_, duplicate := a.Files[entry.ID]
		if !validID(entry.ID) || !ok || duplicate {
			return Snapshot{}, m, a, fmt.Errorf("unknown or duplicate prompt id: %s", entry.ID)
		}
		if entry.BaseSHA256 != sum([]byte(builtin)) {
			return Snapshot{}, m, a, fmt.Errorf("default prompt changed; review baseSha256 for %s", entry.ID)
		}
		body, err := read(root, entry.ID+".md", maxTemplate)
		if err != nil {
			return Snapshot{}, m, a, err
		}
		if err = validate(entry.ID, string(body), builtin); err != nil {
			return Snapshot{}, m, a, err
		}
		m.Files[i].SHA256 = sum(body)
		a.Files[entry.ID] = override{string(body), entry.BaseSHA256, sum(body)}
		base.values[entry.ID] = string(body)
		base.sources[entry.ID] = "override"
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return Snapshot{}, m, a, err
	}
	if len(raw) > maxBundle {
		return Snapshot{}, m, a, errors.New("prompt bundle exceeds limit")
	}
	// Editing isn't required to take our CLI lock. Re-read all sources before
	// publication so a concurrent save produces an error, never a partial bundle.
	again, err := readManifest(root, false)
	if err != nil {
		return Snapshot{}, m, a, err
	}
	if len(again.Files) != len(m.Files) {
		return Snapshot{}, m, a, errors.New("prompt manifest changed during validation")
	}
	for i, entry := range again.Files {
		if entry.ID != m.Files[i].ID || entry.BaseSHA256 != m.Files[i].BaseSHA256 {
			return Snapshot{}, m, a, errors.New("prompt manifest changed during validation")
		}
		if omit[entry.ID] {
			continue
		}
		body, err := read(root, entry.ID+".md", maxTemplate)
		if err != nil || sum(body) != m.Files[i].SHA256 {
			return Snapshot{}, m, a, errors.New("prompt changed during validation")
		}
	}
	kept := m.Files[:0]
	for _, entry := range m.Files {
		if !omit[entry.ID] {
			kept = append(kept, entry)
		}
	}
	m.Files = kept
	snapshot := makeSnapshot(base.values, base.sources)
	saved, err := json.Marshal(snapshot)
	if err != nil {
		return Snapshot{}, m, a, err
	}
	if len(saved) > maxBundle {
		return Snapshot{}, m, a, errors.New("resolved prompt snapshot exceeds limit")
	}
	return snapshot, m, a, nil
}

// Validate reads the complete draft without publishing or changing any file.
func Validate(dir string) (Snapshot, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	snapshot, _, _, err := prepare(root)
	return snapshot, err
}

// Apply publishes one atomic bundle. Edited source files are never consulted by
// model execution; concurrent readers see either the old or the new snapshot.
func Apply(dir string) (Snapshot, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	unlock, err := lockEdit(root)
	if err != nil {
		return Snapshot{}, err
	}
	defer unlock()
	snapshot, m, a, err := prepare(root)
	if err != nil {
		return Snapshot{}, err
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].ID < m.Files[j].ID })
	if err = writeJSON(root, "manifest.json", m); err != nil {
		return Snapshot{}, err
	}
	if err = writeJSON(root, "active.json", a); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func lockEdit(root *os.Root) (func(), error) {
	f, err := root.OpenFile(".edit-lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("prompt edit lock (if a prior CLI crashed, remove .edit-lock after confirming no editor is running): %w", err)
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	return func() { _ = root.Remove(".edit-lock") }, nil
}
func writeJSON(root *os.Root, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	var entropy [12]byte
	if _, err = rand.Read(entropy[:]); err != nil {
		return err
	}
	temp := ".write-" + hex.EncodeToString(entropy[:])
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	n, err := f.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	if err = root.Rename(temp, name); err != nil {
		return err
	}
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Reset removes overrides atomically from the effective bundle, retaining drafts.
func Reset(dir, id string, all bool) (Snapshot, error) {
	if !all {
		if _, ok := Defaults().values[id]; !validID(id) || !ok {
			return Snapshot{}, fmt.Errorf("unknown prompt id: %s", id)
		}
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	unlock, err := lockEdit(root)
	if err != nil {
		return Snapshot{}, err
	}
	defer unlock()
	original, err := readManifest(root, true)
	if err != nil {
		return Snapshot{}, err
	}
	omit := map[string]bool{id: true}
	if all {
		for _, f := range original.Files {
			omit[f.ID] = true
		}
	}
	s, m, a, err := prepareExcept(root, omit)
	if err != nil {
		return Snapshot{}, err
	}
	if err = writeJSON(root, "manifest.json", m); err != nil {
		return Snapshot{}, err
	}
	if err = writeJSON(root, "active.json", a); err != nil {
		restore := writeJSON(root, "manifest.json", original)
		return Snapshot{}, errors.Join(err, restore)
	}
	return s, nil
}
